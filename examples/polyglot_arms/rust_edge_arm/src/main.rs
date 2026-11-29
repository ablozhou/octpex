use std::env;
use std::fs;
use std::io::{Read, Write};
use std::net::{TcpListener, TcpStream};
use std::thread;
use std::time::Duration;

const ARM_ID: &str = "arm-rust-weather";

fn json_escape(input: &str) -> String {
    let mut out = String::with_capacity(input.len());
    for ch in input.chars() {
        match ch {
            '\\' => out.push_str("\\\\"),
            '"' => out.push_str("\\\""),
            '\n' => out.push_str("\\n"),
            '\r' => {}
            _ => out.push(ch),
        }
    }
    out
}

fn extract_json_field(body: &str, key: &str) -> String {
    let needle = format!("\"{}\"", key);
    if let Some(pos) = body.find(&needle) {
        let rest = &body[pos + needle.len()..];
        if let Some(colon) = rest.find(':') {
            let after = rest[colon + 1..].trim_start();
            if let Some(stripped) = after.strip_prefix('"') {
                let mut val = String::new();
                let mut escaped = false;
                for ch in stripped.chars() {
                    if escaped {
                        val.push(ch);
                        escaped = false;
                    } else if ch == '\\' {
                        escaped = true;
                    } else if ch == '"' {
                        return val;
                    } else {
                        val.push(ch);
                    }
                }
            }
        }
    }
    String::new()
}

fn query_weather(location_raw: &str, unit_raw: &str) -> String {
    let location = if location_raw.trim().is_empty() {
        "Beijing"
    } else {
        location_raw.trim()
    };
    let unit = unit_raw.trim().to_lowercase();

    let (temp_c, condition) = match location.to_lowercase().as_str() {
        "beijing" => (22, "Clear"),
        "tokyo" => (24, "Partly Cloudy"),
        "paris" => (18, "Light Breeze"),
        "sydney" => (26, "Sunny"),
        "london" => (15, "Overcast"),
        "new york" => (20, "Sunny"),
        _ => (21, "Clear"),
    };
    let temp_f = (temp_c * 9) / 5 + 32;

    let temp_display = match unit.as_str() {
        "f" | "fahrenheit" => format!("{}°F", temp_f),
        "dual" => format!("{}°C / {}°F", temp_c, temp_f),
        _ => format!("{}°C", temp_c),
    };

    format!("[{}] Weather in {}: {} ({})", ARM_ID, location, temp_display, condition)
}

fn send_http_post(host_port: &str, path: &str, json_body: &str, arm_key: &str) {
    if let Ok(mut stream) = TcpStream::connect(host_port) {
        let _ = stream.set_write_timeout(Some(Duration::from_secs(3)));
        let auth_hdr = if arm_key.is_empty() {
            String::new()
        } else {
            format!("X-Octpex-Arm-Key: {}\r\n", arm_key)
        };
        let req = format!(
            "POST {} HTTP/1.1\r\nHost: {}\r\nContent-Type: application/json\r\n{}Content-Length: {}\r\nConnection: close\r\n\r\n{}",
            path, host_port, auth_hdr, json_body.len(), json_body
        );
        let _ = stream.write_all(req.as_bytes());
    }
}

fn handle_client(mut stream: TcpStream) {
    let mut buf = [0u8; 65536];
    let n = match stream.read(&mut buf) {
        Ok(n) if n > 0 => n,
        _ => return,
    };
    let req = String::from_utf8_lossy(&buf[..n]);
    let body = req.split("\r\n\r\n").nth(1).unwrap_or("");
    let location = extract_json_field(body, "location");
    let unit = extract_json_field(body, "unit");

    let msg = query_weather(&location, &unit);
    let json_resp = format!(
        "{{\"status\":\"SUCCESS\",\"output_message\":\"{}\",\"metadata\":{{\"arm_id\":\"{}\",\"runtime\":\"rust-native\"}}}}",
        json_escape(&msg),
        ARM_ID
    );
    let http_resp = format!(
        "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{}",
        json_resp.len(),
        json_resp
    );
    let _ = stream.write_all(http_resp.as_bytes());
}

fn load_skill_prompt() -> String {
    let mut parts = Vec::new();
    for rel in ["AGENT.md", "skills/weather_query/SKILL.md"] {
        for base in [".", "examples/polyglot_arms/rust_edge_arm"] {
            let p = format!("{}/{}", base, rel);
            if let Ok(content) = fs::read_to_string(&p) {
                parts.push(content.trim().to_string());
                break;
            }
        }
    }
    parts.join("\n\n")
}

fn main() {
    let port: u16 = env::args()
        .nth(1)
        .and_then(|s| s.parse().ok())
        .unwrap_or(8084);
    let brain_addr = env::var("OCTPEX_BRAIN_ADDR").unwrap_or_else(|_| "127.0.0.1:8080".to_string());
    let arm_key = env::var("OCTPEX_ARM_KEY").unwrap_or_default();

    let listener = TcpListener::bind(("0.0.0.0", port)).expect("failed to bind TCP port");
    println!("[{}] Listening on http://127.0.0.1:{}/api/v1/dispatch", ARM_ID, port);

    let skill_prompt = json_escape(&load_skill_prompt());
    let manifest = format!(
        "{{\"arm_id\":\"{}\",\"role_name\":\"Rust Weather Query Arm\",\"runtime_adapter\":\"rust-native\",\"endpoint\":\"http://127.0.0.1:{}/api/v1/dispatch\",\"capabilities\":[{{\"name\":\"get_current_temperature\",\"description\":\"Returns current temperature and weather condition for a given city (unit: c, f, or dual).\",\"required_parameters\":[\"location\"],\"optional_parameters\":[\"unit\"]}}],\"skills\":[{{\"id\":\"weather_query_rust\",\"name\":\"Weather Query (Rust)\",\"category\":\"utility/weather\",\"parent_category\":\"utility\",\"description\":\"Queries current weather for a city.\",\"system_prompt\":\"{}\"}}],\"telemetry\":{{\"status\":\"HEALTHY\"}}}}",
        ARM_ID, port, skill_prompt
    );
    send_http_post(&brain_addr, "/api/v1/register", &manifest, &arm_key);

    let hb_brain = brain_addr.clone();
    let hb_key = arm_key.clone();
    thread::spawn(move || loop {
        thread::sleep(Duration::from_secs(5));
        let hb = format!("{{\"arm_id\":\"{}\",\"status\":\"HEALTHY\"}}", ARM_ID);
        send_http_post(&hb_brain, "/api/v1/heartbeat", &hb, &hb_key);
    });

    for stream in listener.incoming().flatten() {
        thread::spawn(move || handle_client(stream));
    }
}
