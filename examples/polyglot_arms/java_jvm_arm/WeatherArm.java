import com.sun.net.httpserver.HttpExchange;
import com.sun.net.httpserver.HttpServer;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.InetSocketAddress;
import java.net.URI;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Map;
import java.util.concurrent.Executors;
import java.util.concurrent.ScheduledExecutorService;
import java.util.concurrent.TimeUnit;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/**
 * Java (JDK 11+) Weather Query Octo-Arm.
 *
 * Run directly with zero external dependencies:
 *   java WeatherArm.java 8083
 */
public class WeatherArm {
    private static final String ARM_ID = "arm-java-weather";
    private static final String BRAIN_URL = envOrDefault("OCTPEX_BRAIN_URL", "http://127.0.0.1:8080");
    private static final String ARM_KEY = envOrDefault("OCTPEX_ARM_KEY", "");
    private static final HttpClient HTTP = HttpClient.newHttpClient();

    private static final Map<String, int[]> CITY_TEMP_C = Map.of(
        "beijing", new int[]{22},
        "tokyo", new int[]{24},
        "paris", new int[]{18},
        "sydney", new int[]{26},
        "london", new int[]{15},
        "new york", new int[]{20}
    );

    private static final Map<String, String> CITY_COND = Map.of(
        "beijing", "Clear",
        "tokyo", "Partly Cloudy",
        "paris", "Light Breeze",
        "sydney", "Sunny",
        "london", "Overcast",
        "new york", "Sunny"
    );

    public static void main(String[] args) throws Exception {
        int port = args.length > 0 ? Integer.parseInt(args[0]) : 8083;
        HttpServer server = HttpServer.create(new InetSocketAddress("0.0.0.0", port), 0);
        server.createContext("/api/v1/dispatch", WeatherArm::handleDispatch);
        server.setExecutor(Executors.newFixedThreadPool(4));
        server.start();
        System.out.println("[" + ARM_ID + "] Listening on http://127.0.0.1:" + port + "/api/v1/dispatch");

        try {
            registerWithBrain(port);
            System.out.println("[" + ARM_ID + "] Registered with Octo-Brain at " + BRAIN_URL);
        } catch (Exception e) {
            System.err.println("[" + ARM_ID + "] Registration warning: " + e.getMessage());
        }

        ScheduledExecutorService scheduler = Executors.newSingleThreadScheduledExecutor();
        scheduler.scheduleAtFixedRate(() -> {
            try {
                postBrain("/api/v1/heartbeat", "{\"arm_id\":\"" + ARM_ID + "\",\"status\":\"HEALTHY\"}");
            } catch (Exception ignored) {
            }
        }, 5, 5, TimeUnit.SECONDS);
    }

    private static void handleDispatch(HttpExchange exchange) throws IOException {
        if (!"POST".equalsIgnoreCase(exchange.getRequestMethod())) {
            exchange.sendResponseHeaders(405, -1);
            return;
        }
        String body;
        try (InputStream is = exchange.getRequestBody()) {
            body = new String(is.readAllBytes(), StandardCharsets.UTF_8);
        }

        String location = extractJsonString(body, "location");
        if (location.isEmpty()) location = "Beijing";
        String unit = extractJsonString(body, "unit").toLowerCase();
        if (unit.isEmpty()) unit = "c";

        String key = location.trim().toLowerCase();
        int tempC = CITY_TEMP_C.containsKey(key) ? CITY_TEMP_C.get(key)[0] : 21;
        String cond = CITY_COND.getOrDefault(key, "Clear");
        int tempF = Math.round((tempC * 9.0f) / 5.0f + 32.0f);

        String tempDisplay;
        if ("f".equals(unit) || "fahrenheit".equals(unit)) {
            tempDisplay = tempF + "°F";
        } else if ("dual".equals(unit)) {
            tempDisplay = tempC + "°C / " + tempF + "°F";
        } else {
            tempDisplay = tempC + "°C";
        }

        String msg = "[" + ARM_ID + "] Weather in " + location.trim() + ": " + tempDisplay + " (" + cond + ")";
        String jsonResp = "{\"status\":\"SUCCESS\",\"output_message\":\"" + escapeJson(msg)
            + "\",\"metadata\":{\"arm_id\":\"" + ARM_ID + "\",\"runtime\":\"java-"
            + System.getProperty("java.version") + "\"}}";
        byte[] bytes = jsonResp.getBytes(StandardCharsets.UTF_8);
        exchange.getResponseHeaders().set("Content-Type", "application/json; charset=utf-8");
        exchange.sendResponseHeaders(200, bytes.length);
        try (OutputStream os = exchange.getResponseBody()) {
            os.write(bytes);
        }
    }

    private static String loadSkillPrompt() {
        StringBuilder sb = new StringBuilder();
        for (String rel : new String[]{"AGENT.md", "skills/weather_query/SKILL.md"}) {
            for (Path base : new Path[]{Path.of("."), Path.of("examples/polyglot_arms/java_jvm_arm")}) {
                Path p = base.resolve(rel);
                if (Files.exists(p)) {
                    try {
                        if (!sb.isEmpty()) sb.append("\n\n");
                        sb.append(Files.readString(p, StandardCharsets.UTF_8).trim());
                        break;
                    } catch (IOException ignored) {}
                }
            }
        }
        return sb.toString();
    }

    private static void registerWithBrain(int port) throws Exception {
        String skillPrompt = escapeJson(loadSkillPrompt());
        String manifest = "{"
            + "\"arm_id\":\"" + ARM_ID + "\","
            + "\"role_name\":\"Java Weather Query Arm\","
            + "\"runtime_adapter\":\"java-jdk-" + System.getProperty("java.version") + "\","
            + "\"endpoint\":\"http://127.0.0.1:" + port + "/api/v1/dispatch\","
            + "\"capabilities\":[{\"name\":\"get_current_temperature\",\"description\":\"Returns current temperature and weather condition for a given city (unit: c, f, or dual).\",\"required_parameters\":[\"location\"],\"optional_parameters\":[\"unit\"]}],"
            + "\"skills\":[{\"id\":\"weather_query_java\",\"name\":\"Weather Query (Java)\",\"category\":\"utility/weather\",\"parent_category\":\"utility\",\"description\":\"Queries current weather for a city.\",\"system_prompt\":\"" + skillPrompt + "\"}],"
            + "\"telemetry\":{\"status\":\"HEALTHY\"}"
            + "}";
        postBrain("/api/v1/register", manifest);
    }

    private static void postBrain(String path, String jsonBody) throws Exception {
        HttpRequest.Builder req = HttpRequest.newBuilder()
            .uri(URI.create(BRAIN_URL + path))
            .header("Content-Type", "application/json")
            .POST(HttpRequest.BodyPublishers.ofString(jsonBody));
        if (!ARM_KEY.isEmpty()) {
            req.header("X-Octpex-Arm-Key", ARM_KEY);
        }
        HTTP.send(req.build(), HttpResponse.BodyHandlers.discarding());
    }

    private static String extractJsonString(String json, String key) {
        Matcher m = Pattern.compile("\"" + key + "\"\\s*:\\s*\"((?:\\\\.|[^\"])*)\"").matcher(json);
        if (m.find()) {
            return m.group(1).replace("\\n", "\n").replace("\\\"", "\"").replace("\\\\", "\\");
        }
        return "";
    }

    private static String escapeJson(String s) {
        return s.replace("\\", "\\\\").replace("\"", "\\\"").replace("\n", "\\n").replace("\r", "");
    }

    private static String envOrDefault(String name, String fallback) {
        String val = System.getenv(name);
        return (val != null && !val.isEmpty()) ? val : fallback;
    }
}
