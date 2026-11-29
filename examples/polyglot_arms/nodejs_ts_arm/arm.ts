import http, { IncomingMessage, ServerResponse } from "node:http";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const __dirname = path.dirname(fileURLToPath(import.meta.url));

interface NervousEnvelope {
  envelope_id?: string;
  trace_id?: string;
  session_id?: string;
  target_capability?: string;
  parameters?: Record<string, unknown>;
}

interface StepResult {
  status: "SUCCESS" | "RETRY" | "ESCALATED" | "FAILED";
  output_message: string;
  metadata?: Record<string, unknown>;
}

const PORT = Number(process.argv[2] || process.env.PORT || 8082);
const BRAIN_URL = process.env.OCTPEX_BRAIN_URL || "http://127.0.0.1:8080";
const ARM_KEY = process.env.OCTPEX_ARM_KEY || "";
const ARM_ID = "arm-ts-weather";

const CITY_WEATHER_C: Record<string, { tempC: number; condition: string }> = {
  beijing: { tempC: 22, condition: "Clear" },
  tokyo: { tempC: 24, condition: "Partly Cloudy" },
  paris: { tempC: 18, condition: "Light Breeze" },
  sydney: { tempC: 26, condition: "Sunny" },
  london: { tempC: 15, condition: "Overcast" },
  "new york": { tempC: 20, condition: "Sunny" },
};

function queryWeather(locationRaw: string, unitRaw: string): StepResult {
  const location = (locationRaw || "Beijing").trim();
  const unit = (unitRaw || "c").trim().toLowerCase();
  const entry = CITY_WEATHER_C[location.toLowerCase()] || { tempC: 21, condition: "Clear" };
  const tempF = Math.round((entry.tempC * 9) / 5 + 32);

  let tempDisplay = `${entry.tempC}°C`;
  if (unit === "f" || unit === "fahrenheit") {
    tempDisplay = `${tempF}°F`;
  } else if (unit === "dual") {
    tempDisplay = `${entry.tempC}°C / ${tempF}°F`;
  }

  return {
    status: "SUCCESS",
    output_message: `[${ARM_ID}] Weather in ${location}: ${tempDisplay} (${entry.condition})`,
    metadata: { arm_id: ARM_ID, runtime: "nodejs-typescript", location, unit },
  };
}

async function postBrain(endpointPath: string, body: unknown): Promise<void> {
  const headers: Record<string, string> = { "Content-Type": "application/json" };
  if (ARM_KEY) headers["X-Octpex-Arm-Key"] = ARM_KEY;
  await fetch(`${BRAIN_URL}${endpointPath}`, {
    method: "POST",
    headers,
    body: JSON.stringify(body),
  });
}

function loadSkillPrompt(): string {
  const parts: string[] = [];
  for (const rel of ["AGENT.md", path.join("skills", "weather_query", "SKILL.md")]) {
    const p = path.join(__dirname, rel);
    if (fs.existsSync(p)) parts.push(fs.readFileSync(p, "utf-8").trim());
  }
  return parts.join("\n\n");
}

function buildManifest() {
  return {
    arm_id: ARM_ID,
    role_name: "TypeScript/Node.js Weather Query Arm",
    runtime_adapter: "nodejs-typescript",
    endpoint: `http://127.0.0.1:${PORT}/api/v1/dispatch`,
    capabilities: [
      {
        name: "get_current_temperature",
        description: "Returns current temperature and weather condition for a given city (unit: c, f, or dual).",
        required_parameters: ["location"],
        optional_parameters: ["unit"],
      },
    ],
    skills: [
      {
        id: "weather_query_ts",
        name: "Weather Query (TypeScript)",
        category: "utility/weather",
        parent_category: "utility",
        description: "Queries current weather for a city in Celsius, Fahrenheit, or Dual mode.",
        system_prompt: loadSkillPrompt(),
      },
    ],
    telemetry: { status: "HEALTHY" },
  };
}

async function registerWithBrain(): Promise<void> {
  await postBrain("/api/v1/register", buildManifest());
}

const server = http.createServer((req: IncomingMessage, res: ServerResponse) => {
  if (req.method === "GET" && req.url === "/manifest") {
    res.writeHead(200, { "Content-Type": "application/json" });
    res.end(JSON.stringify(buildManifest()));
    return;
  }
  if (req.method === "POST" && req.url === "/api/v1/dispatch") {
    let raw = "";
    req.on("data", (chunk) => (raw += chunk));
    req.on("end", () => {
      try {
        const env = JSON.parse(raw) as NervousEnvelope;
        const params = env.parameters || {};
        const result = queryWeather(String(params.location || "Beijing"), String(params.unit || "c"));
        res.writeHead(200, { "Content-Type": "application/json" });
        res.end(JSON.stringify(result));
      } catch (err) {
        res.writeHead(400, { "Content-Type": "application/json" });
        res.end(JSON.stringify({ status: "FAILED", output_message: String(err) }));
      }
    });
    return;
  }
  res.writeHead(404);
  res.end();
});

server.listen(PORT, "0.0.0.0", async () => {
  console.log(`[${ARM_ID}] Listening on http://127.0.0.1:${PORT}/api/v1/dispatch`);
  try {
    await registerWithBrain();
    console.log(`[${ARM_ID}] Registered with Octo-Brain at ${BRAIN_URL}`);
  } catch (err) {
    console.warn(`[${ARM_ID}] Initial registration failed:`, err);
  }
  setInterval(() => {
    postBrain("/api/v1/heartbeat", { arm_id: ARM_ID, status: "HEALTHY" }).catch(() => {});
  }, 5000);
});
