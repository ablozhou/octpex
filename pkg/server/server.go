package server

import (
	"bytes"
	"context"
	"crypto/tls"
	_ "embed"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"octpex/pkg/system_arms/generic"
	"octpex/pkg/brain"
	"octpex/pkg/bus"
	"octpex/pkg/config"
	"octpex/pkg/protocol"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"octpex/pkg/substrate"
	"octpex/pkg/telemetry"
	"sync"
	"time"
)

// ServerConfig defines network parameters for the HTTP dashboard.
type ServerConfig struct {
	TLS                       *tls.Config `json:"-"`
	Port                      int         `json:"port"` // Default: 8080
	DefaultFallbackCapability string      `json:"default_fallback_capability,omitempty"`
	AllowWebMCP               bool        `json:"allow_web_mcp,omitempty"`      // Explicitly allow mcp_servers via /api/v1/arms/mount
	WorkspaceArmsDir          string      `json:"workspace_arms_dir,omitempty"` // Directory to persist Web-mounted arms (default: "arms")
	ArmAdmissionKey           string      `json:"-"`                            // Optional admission token required to register/mount/unmount arms
}

// SystemEvent represents a real-time event broadcast over SSE.
type SystemEvent struct {
	Timestamp time.Time `json:"timestamp"`
	Type      string    `json:"type"` // "CONNECTED", "ENVELOPE_DISPATCH", "LATERAL_HANDOFF"
	Source    string    `json:"source"`
	Target    string    `json:"target"`
	Details   string    `json:"details"`
}

type Publisher interface {
	Publish(context.Context, *protocol.NervousEnvelope) (*protocol.StepResult, error)
}
type Topology interface {
	ListHealthyArms() []*protocol.ArmManifest
}

// HTTPServer provides a REST API and embedded biomimetic web dashboard.
type HTTPServer struct {
	config      ServerConfig
	runtimeCfg  *config.Config
	bus         Publisher
	registry    Topology
	substrate   substrate.DataSubstrateSPI
	finops      *telemetry.FinOpsCollector
	frontier    *brain.FrontierClient
	httpSrv     *http.Server
	subscribers  map[chan SystemEvent]bool
	mountedArms  map[string]context.CancelFunc
	modelAPIKeys map[string]string
	eventsMu     sync.RWMutex
	mu           sync.RWMutex
}

// NewHTTPServer creates an initialized HTTP server.
func NewHTTPServer(
	cfg ServerConfig,
	bus Publisher,
	registry Topology,
	sub substrate.DataSubstrateSPI,
	finops *telemetry.FinOpsCollector,
) *HTTPServer {
	if cfg.Port <= 0 {
		cfg.Port = 8080
	}
	if cfg.WorkspaceArmsDir == "" {
		cfg.WorkspaceArmsDir = "arms"
	}
	s := &HTTPServer{
		config:      cfg,
		bus:         bus,
		registry:    registry,
		substrate:   sub,
		finops:      finops,
		subscribers:  make(map[chan SystemEvent]bool),
		mountedArms:  make(map[string]context.CancelFunc),
		modelAPIKeys: make(map[string]string),
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleIndex)
	mux.HandleFunc("/favicon.ico", s.handleFavicon)
	mux.HandleFunc("/api/v1/topology", s.handleTopology)
	mux.HandleFunc("/api/v1/finops", s.handleFinOps)
	mux.HandleFunc("/api/v1/dispatch", s.handleDispatch)
	mux.HandleFunc("/api/v1/events", s.handleEvents)
	mux.HandleFunc("/api/v1/register", s.handleRegister)
	mux.HandleFunc("/api/v1/heartbeat", s.handleHeartbeat)
	mux.HandleFunc("/api/v1/chat", s.handleChat)
	mux.HandleFunc("/api/v1/skills/tree", s.handleSkillTree)
	mux.HandleFunc("/api/v1/arms/mount", s.handleMountGenericArm)
	mux.HandleFunc("/api/v1/arms/unmount", s.handleUnmountGenericArm)
	mux.HandleFunc("/api/v1/arms", s.handleArmsCRUD)
	mux.HandleFunc("/api/v1/models/test", s.handleTestModel)
	mux.HandleFunc("/api/v1/models/discover", s.handleDiscoverModels)
	mux.HandleFunc("/api/v1/models", s.handleModels)
	mux.HandleFunc("/api/v1/config", s.handleConfig)

	s.httpSrv = &http.Server{
		Addr:    fmt.Sprintf(":%d", cfg.Port),
		Handler: mux,
	}

	return s
}

// ServeHTTP exposes the same routes to an embedding server or an in-process caller.
func (s *HTTPServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.httpSrv.Handler.ServeHTTP(w, r)
}

// BroadcastEvent publishes an event to all connected SSE clients.
func (s *HTTPServer) BroadcastEvent(evt SystemEvent) {
	if evt.Timestamp.IsZero() {
		evt.Timestamp = time.Now()
	}
	s.eventsMu.RLock()
	defer s.eventsMu.RUnlock()
	for ch := range s.subscribers {
		select {
		case ch <- evt:
		default:
		}
	}
}

func (s *HTTPServer) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming unsupported", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	ch := make(chan SystemEvent, 16)
	s.eventsMu.Lock()
	s.subscribers[ch] = true
	s.eventsMu.Unlock()

	defer func() {
		s.eventsMu.Lock()
		delete(s.subscribers, ch)
		s.eventsMu.Unlock()
	}()

	// Send initial connect handshake
	fmt.Fprintf(w, "data: %s\n\n", `{"type":"CONNECTED","details":"Octpex real-time nervous pulse stream active"}`)
	flusher.Flush()

	for {
		select {
		case <-r.Context().Done():
			return
		case evt, ok := <-ch:
			if !ok {
				return
			}
			data, err := json.Marshal(evt)
			if err == nil {
				fmt.Fprintf(w, "data: %s\n\n", string(data))
				flusher.Flush()
			}
		}
	}
}

// Start begins listening on the configured HTTP port in a background goroutine.
func (s *HTTPServer) Start() error {
	ln, err := net.Listen("tcp", s.httpSrv.Addr)
	if err != nil {
		return err
	}
	if s.config.TLS != nil {
		ln = tls.NewListener(ln, s.config.TLS)
	}
	go s.httpSrv.Serve(ln)
	return nil
}

// Stop gracefully shuts down the HTTP server.
func (s *HTTPServer) Stop(ctx context.Context) error {
	return s.httpSrv.Shutdown(ctx)
}

// Shutdown is an alias for Stop to support standard server shutdown interfaces.
func (s *HTTPServer) Shutdown(ctx context.Context) error {
	return s.Stop(ctx)
}

func (s *HTTPServer) handleTopology(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	var arms []*protocol.ArmManifest
	if s.registry != nil {
		arms = s.registry.ListHealthyArms()
	}

	resp := map[string]any{
		"system":      "Octpex Biomimetic Nervous System",
		"version":     "0.5.0",
		"active_arms": arms,
		"arm_count":   len(arms),
		"timestamp":   time.Now().Unix(),
	}
	_ = json.NewEncoder(w).Encode(resp)
}

func (s *HTTPServer) handleSkillTree(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var arms []*protocol.ArmManifest
	if s.registry != nil {
		arms = s.registry.ListHealthyArms()
	}
	tree := protocol.BuildSkillTree(arms)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(tree)
}

func (s *HTTPServer) handleFinOps(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if s.finops == nil {
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "no_finops_collector"})
		return
	}
	summary := s.finops.GenerateSummary(1500)
	_ = json.NewEncoder(w).Encode(summary)
}

func (s *HTTPServer) handleDispatch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	peer := r.Header.Get("X-Octpex-Federation-Source")
	if peer != "" && (r.TLS == nil || len(r.TLS.VerifiedChains) == 0 || r.TLS.VerifiedChains[0][0].VerifyHostname(peer) != nil) {
		http.Error(w, "unverified federation peer", http.StatusForbidden)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var env protocol.NervousEnvelope
	if err := json.NewDecoder(r.Body).Decode(&env); err != nil {
		http.Error(w, fmt.Sprintf("invalid envelope payload: %v", err), http.StatusBadRequest)
		return
	}

	if env.EnvelopeID == "" {
		env.EnvelopeID = fmt.Sprintf("env-web-%d", time.Now().UnixNano())
	}
	if env.TraceID == "" {
		env.TraceID = fmt.Sprintf("trace-web-%d", time.Now().UnixNano())
	}
	if env.SessionID == "" {
		env.SessionID = "sess-web-ui"
	}
	if env.SourceNode == "" {
		env.SourceNode = "web-ui-operator"
	}
	if peer != "" {
		if env.Plane != protocol.PlaneLateral || env.HopCount < 1 || env.Security.MaxAllowedHops < 1 || env.Security.MaxAllowedHops > 2 || !slices.Contains(env.Security.AllowedCapabilities, env.TargetCapability) {
			http.Error(w, "invalid forwarded scope", http.StatusForbidden)
			return
		}
	} else {
		if (env.Plane != "" && env.Plane != protocol.PlaneVertical) || env.HopCount != 0 {
			http.Error(w, "expected initial vertical dispatch", http.StatusForbidden)
			return
		}
		env.Plane = protocol.PlaneVertical
		env.Security = protocol.DefaultSecurityContext(env.SessionID)
		env.Security.AllowMutation = false
	}

	normalizeEnvelopePaths(env.Parameters)

	budget, estimateDesc := estimateTaskBudget(env.TargetCapability, env.Parameters)
	ctx, cancel := context.WithTimeout(r.Context(), budget)
	defer cancel()
	_ = estimateDesc

	result, err := s.bus.Publish(ctx, &env)
	s.BroadcastEvent(SystemEvent{
		Timestamp: time.Now(),
		Type:      "ENVELOPE_DISPATCH",
		Source:    env.SourceNode,
		Target:    env.TargetCapability,
		Details:   fmt.Sprintf("Dispatched %s (Session: %s, Trace: %s)", env.EnvelopeID, env.SessionID, env.TraceID),
	})

	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": err.Error()})
		return
	}

	_ = json.NewEncoder(w).Encode(result)
}

func (s *HTTPServer) handleRegister(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.checkArmAuth(r, "") {
		http.Error(w, "unauthorized: invalid or missing X-Octpex-Arm-Key", http.StatusUnauthorized)
		return
	}
	var manifest protocol.ArmManifest
	if err := json.NewDecoder(r.Body).Decode(&manifest); err != nil {
		http.Error(w, fmt.Sprintf("invalid manifest: %v", err), http.StatusBadRequest)
		return
	}
	if manifest.ArmID == "" {
		http.Error(w, "arm_id is required", http.StatusBadRequest)
		return
	}
	if manifest.Telemetry.Status == "" {
		manifest.Telemetry.Status = "HEALTHY"
	}
	manifest.Telemetry.LastHeartbeatUnix = time.Now().Unix()

	// Register with Topology registry if registrable
	if reg, ok := s.registry.(interface {
		RegisterArm(*protocol.ArmManifest) error
		DeregisterArm(string) error
	}); ok {
		_ = reg.DeregisterArm(manifest.ArmID)
		_ = reg.RegisterArm(&manifest)
	}

	// Wire HTTP proxy forwarder on the bus for external endpoints
	if manifest.Endpoint != "" {
		if subBus, ok := s.bus.(interface {
			Subscribe(string, bus.MessageHandler)
		}); ok {
			endpoint := manifest.Endpoint
			for _, cap := range manifest.CapabilityTags {
				subBus.Subscribe(cap, func(ctx context.Context, env *protocol.NervousEnvelope) (*protocol.StepResult, error) {
					bodyBytes, _ := json.Marshal(env)
					targetURL := strings.TrimRight(endpoint, "/") + "/api/v1/dispatch"
					req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(bodyBytes))
					if err != nil {
						return nil, err
					}
					req.Header.Set("Content-Type", "application/json")
					resp, err := http.DefaultClient.Do(req)
					if err != nil {
						return nil, fmt.Errorf("failed to dispatch to arm %s: %w", endpoint, err)
					}
					defer resp.Body.Close()
					if resp.StatusCode != http.StatusOK {
						var errBody map[string]any
						_ = json.NewDecoder(resp.Body).Decode(&errBody)
						errMsg := fmt.Sprintf("arm returned HTTP %d", resp.StatusCode)
						if e, ok := errBody["error"].(string); ok && e != "" {
							errMsg += ": " + e
						}
						return nil, fmt.Errorf("%s", errMsg)
					}
					var res struct {
						Status     string               `json:"status"`
						StepResult *protocol.StepResult `json:"step_result"`
						Output     any                  `json:"output"`
						Error      string               `json:"error"`
					}
					if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
						return nil, err
					}
					if res.StepResult != nil {
						return res.StepResult, nil
					}
					outMsg, _ := json.Marshal(res.Output)
					return &protocol.StepResult{
						Status:        "SUCCESS",
						OutputMessage: string(outMsg),
					}, nil
				})
			}
		}
	}

	skillsInfo := ""
	if len(manifest.Skills) > 0 {
		skillsInfo = fmt.Sprintf(", %d registered skills", len(manifest.Skills))
	}
	s.BroadcastEvent(SystemEvent{
		Timestamp: time.Now(),
		Type:      "ARM_REGISTERED",
		Source:    manifest.ArmID,
		Target:    strings.Join(manifest.CapabilityTags, ","),
		Details:   fmt.Sprintf("Arm %s online with capabilities %v%s (Endpoint: %s)", manifest.ArmID, manifest.CapabilityTags, skillsInfo, manifest.Endpoint),
	})

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"status": "REGISTERED", "arm_id": manifest.ArmID})
}

func (s *HTTPServer) handleHeartbeat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var hb struct {
		ArmID      string `json:"arm_id"`
		Status     string `json:"status"`
		QueueDepth int    `json:"queue_depth"`
	}
	if err := json.NewDecoder(r.Body).Decode(&hb); err != nil || hb.ArmID == "" {
		http.Error(w, "invalid heartbeat", http.StatusBadRequest)
		return
	}
	status := hb.Status
	if status == "" {
		status = "HEALTHY"
	}
	if reg, ok := s.registry.(interface {
		Heartbeat(string, int, string) error
	}); ok {
		_ = reg.Heartbeat(hb.ArmID, hb.QueueDepth, status)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"status": "ACK", "arm_id": hb.ArmID})
}

// SetFrontierClient injects a frontier LLM client for central brain reasoning.
func (s *HTTPServer) SetFrontierClient(fc *brain.FrontierClient) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.frontier = fc
}

func (s *HTTPServer) handleChat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Message string `json:"message"`
		Prompt  string `json:"prompt"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	userText := strings.TrimSpace(req.Message)
	if userText == "" {
		userText = strings.TrimSpace(req.Prompt)
	}
	if userText == "" {
		http.Error(w, "message or prompt is required", http.StatusBadRequest)
		return
	}

	targetCap, params := parseChatCommand(userText, s.registry, s.config.DefaultFallbackCapability)

	// If fast L0 matcher didn't find a capability, ask Octo-Brain Frontier LLM to semantically route to an active arm.
	if targetCap == "" {
		if routedCap, routedParams := s.routeViaFrontier(r.Context(), userText, params); routedCap != "" {
			targetCap = routedCap
			params = routedParams
		}
	}

	// If no specific edge arm capability was matched, Central Brain handles directly
	if targetCap == "" {
		replyText := s.brainDirectReply(r.Context(), userText)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"role":                  "assistant",
			"reply":                 replyText,
			"dispatched_capability": "central-brain",
		})
		return
	}

	env := protocol.NewEnvelope(
		fmt.Sprintf("env-chat-%d", time.Now().UnixNano()),
		fmt.Sprintf("trace-chat-%d", time.Now().UnixNano()),
		fmt.Sprintf("sess-chat-%d", time.Now().UnixNano()),
		protocol.PlaneVertical,
		protocol.MsgTaskDispatch,
		"octo-brain-chat",
	)
	env.TargetCapability = targetCap
	env.Parameters = params

	budget, estimateDesc := estimateTaskBudget(env.TargetCapability, env.Parameters)
	s.BroadcastEvent(SystemEvent{
		Type:    "TASK_ESTIMATE",
		Source:  "octo-brain",
		Target:  targetCap,
		Details: estimateDesc,
	})
	ctx, cancel := context.WithTimeout(r.Context(), budget)
	defer cancel()

	started := time.Now()
	result, err := s.bus.Publish(ctx, env)
	elapsed := time.Since(started)
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		replyText := fmt.Sprintf("Task dispatch failed: %v\n(Hint: Ensure an arm subscribing to '%s' capability is running and registered)", err, targetCap)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"role":              "assistant",
			"reply":             replyText,
			"thinking":          fmt.Sprintf("Target: %s\n%s\nElapsed: %s\nError: %v", targetCap, estimateDesc, elapsed.Round(time.Millisecond), err),
			"has_warning":       true,
			"estimated_seconds": int(budget.Seconds()),
			"error":             err.Error(),
		})
		return
	}

	thinking, replyText, hasWarning := extractThinkingAndReply(result, targetCap, estimateDesc, elapsed)

	_ = json.NewEncoder(w).Encode(map[string]any{
		"role":                  "assistant",
		"reply":                 replyText,
		"thinking":              thinking,
		"has_warning":           hasWarning,
		"estimated_seconds":     int(budget.Seconds()),
		"dispatched_capability": targetCap,
		"envelope_id":           env.EnvelopeID,
		"step_result":           result,
	})
}

// brainDirectReply handles user requests directly in Central Brain when no edge arm capability was targeted.
func (s *HTTPServer) brainDirectReply(ctx context.Context, userText string) string {
	s.mu.RLock()
	fc := s.frontier
	s.mu.RUnlock()

	if fc != nil {
		sysPrompt := "You are Octo-Brain, the central cognitive orchestrator in the Octpex distributed multi-agent system. " +
			"The user's query did not target any specific edge arm capability. " +
			"Provide a concise, helpful answer and guide the user on how to interact with the system."
		if reply, _, err := fc.Complete(ctx, sysPrompt, userText, 0.3); err == nil && strings.TrimSpace(reply) != "" {
			return reply
		} else if err != nil {
			fmt.Fprintf(os.Stderr, "[Octo-Brain] frontier direct reply failed: %v\n", err)
		}
	}

	var sb strings.Builder
	sb.WriteString("I am Octo-Brain, the central cognitive orchestrator.\n\n")
	sb.WriteString(fmt.Sprintf("Your input (\"%s\") does not match any registered edge arm capability.\n\n", userText))

	var activeArms []*protocol.ArmManifest
	if s.registry != nil {
		activeArms = s.registry.ListHealthyArms()
	}

	if len(activeArms) == 0 {
		sb.WriteString("Notice: There are currently no active arm workers registered in the nerve ring.\n")
		sb.WriteString("To enable capabilities, declare arms in your configuration file or launch external arm workers.")
	} else {
		sb.WriteString("Currently available edge arm capabilities in the mesh:\n")
		for _, arm := range activeArms {
			sb.WriteString(fmt.Sprintf("• [%s] %s\n", arm.ArmID, arm.RoleName))
			for _, capTag := range arm.CapabilityTags {
				sb.WriteString(fmt.Sprintf("   - Capability: /%s\n", capTag))
			}
			for _, sk := range arm.Skills {
				sb.WriteString(fmt.Sprintf("   - Skill: %s\n", sk.Name))
			}
		}
		sb.WriteString("\nUsage Hint:\n")
		sb.WriteString("- Invoke a capability directly using a slash command: /<capability> [parameters]\n")
		sb.WriteString("- Pass structured flags (e.g. -path <file>, -dir <directory>, -url <link>, -uri sub://<session>/<key>)\n")
		sb.WriteString("- Or include domain keywords matching registered capabilities.")
	}

	return sb.String()
}

// parseChatCommand parses user input dynamically without hardcoding specific arm capabilities.
// It supports:
// 1. Bracket syntax: {-key value} or {-key=value} (e.g. {-doc ./plan}, {-dir ./docs})
// 2. Standard CLI flags: -key value or --key=value
// 3. Slash commands: /capability-name [flags]
// 4. Registry-driven capability matching against active arms.
// 5. Optional config-driven fallback (only if explicitly set in configuration, never hardcoded).
func parseChatCommand(userText string, topology Topology, defaultFallback ...string) (string, map[string]any) {
	params := make(map[string]any)

	// 1. Parse bracket tags: {-key value} or {-key=value}
	bracketRegex := regexp.MustCompile(`\{[-]{1,2}([a-zA-Z0-9_-]+)(?:[:=\s]+)([^}]+)\}`)
	for _, m := range bracketRegex.FindAllStringSubmatch(userText, -1) {
		k := normalizeParamKey(m[1])
		v := strings.TrimSpace(m[2])
		params[k] = v
	}
	cleaned := bracketRegex.ReplaceAllString(userText, " ")

	// 2. Parse standard CLI flags: -key value or --key=value
	flagRegex := regexp.MustCompile(`(?:\s+|^)[-]{1,2}([a-zA-Z0-9_-]+)(?:=|\s+)(?:"([^"]+)"|'([^']+)'|([^\s]+))`)
	for _, m := range flagRegex.FindAllStringSubmatch(cleaned, -1) {
		k := normalizeParamKey(m[1])
		v := m[4]
		if m[2] != "" {
			v = m[2]
		} else if m[3] != "" {
			v = m[3]
		}
		v = strings.TrimSpace(v)
		if strings.HasPrefix(v, "-") {
			continue
		}
		if _, exists := params[k]; !exists {
			params[k] = v
		}
	}
	cleaned = flagRegex.ReplaceAllString(cleaned, " ")
	cleaned = strings.TrimSpace(cleaned)

	var activeArms []*protocol.ArmManifest
	if topology != nil {
		activeArms = topology.ListHealthyArms()
	}

	targetCap := ""
	textLower := strings.ToLower(cleaned)

	// 3. Check for explicit slash command: /capability
	if strings.HasPrefix(cleaned, "/") {
		parts := strings.Fields(strings.TrimPrefix(cleaned, "/"))
		if len(parts) > 0 {
			cmd := parts[0]
			for _, arm := range activeArms {
				for _, capTag := range arm.CapabilityTags {
					if strings.EqualFold(cmd, capTag) {
						targetCap = capTag
						break
					}
				}
				if targetCap != "" {
					break
				}
			}
			if targetCap == "" {
				targetCap = cmd
			}
			cleaned = strings.TrimSpace(strings.TrimPrefix(cleaned, "/"+cmd))
		}
	}

	// 4. Dynamic capability resolution matching against healthy arms and skills
	if targetCap == "" {
		for _, arm := range activeArms {
			for _, capTag := range arm.CapabilityTags {
				capNormalized := strings.ReplaceAll(strings.ToLower(capTag), "-", " ")
				capNormalized = strings.ReplaceAll(capNormalized, "_", " ")
				if strings.Contains(textLower, strings.ToLower(capTag)) || strings.Contains(textLower, capNormalized) {
					targetCap = capTag
					break
				}
			}
			if targetCap != "" {
				break
			}

			for _, skill := range arm.Skills {
				skillNorm := strings.ReplaceAll(strings.ToLower(skill.ID), "_", " ")
				nameNorm := strings.ToLower(skill.Name)
				if strings.Contains(textLower, skillNorm) || strings.Contains(textLower, nameNorm) {
					if len(arm.CapabilityTags) > 0 {
						targetCap = arm.CapabilityTags[0]
						break
					}
				}
			}
			if targetCap != "" {
				break
			}
		}
	}

	// 5. Natural language target extraction:
	// Priority 1: Explicit protocol prefixes (sub://, http://, https://, file://) are evaluated first.
	// Priority 2: OS filesystem dynamic inspection (os.Stat) to differentiate directories from files,
	//             supporting extensionless files/directories dynamically without hardcoded names.
	if _, hasDir := params["dir"]; !hasDir {
		if _, hasLegacyDir := params["directory"]; !hasLegacyDir {
			if _, hasPath := params["path"]; !hasPath {
				if _, hasURI := params["uri"]; !hasURI {
					if _, hasURL := params["url"]; !hasURL {
						for _, word := range strings.Fields(cleaned) {
							cleanWord := strings.Trim(word, `"'`)
							if cleanWord == "" {
								continue
							}

							// 1. Explicit protocol schemes have top priority
							if strings.HasPrefix(cleanWord, "sub://") {
								params["uri"] = cleanWord
								break
							}
							if strings.HasPrefix(cleanWord, "http://") || strings.HasPrefix(cleanWord, "https://") {
								params["url"] = cleanWord
								break
							}
							cleanWord, _ = strings.CutPrefix(cleanWord, "file://")

							// 2. Direct filesystem stat check
							if fi, err := os.Stat(cleanWord); err == nil {
								if fi.IsDir() {
									params["dir"] = cleanWord
								} else {
									params["path"] = cleanWord
								}
								break
							}

							// 3. Relative path check against Central Brain CWD
							if strings.HasPrefix(cleanWord, ".") || strings.ContainsAny(cleanWord, `/\`) {
								if abs, err := filepath.Abs(cleanWord); err == nil {
									if fi, statErr := os.Stat(abs); statErr == nil {
										if fi.IsDir() {
											params["dir"] = cleanWord
										} else {
											params["path"] = cleanWord
										}
										break
									}
								}
								// Path syntax fallback only when token is pure ASCII path-like (avoids swallowing CJK prefix like "分析文档docs/PRD_CN.md")
								isASCIIPath := true
								for i := 0; i < len(cleanWord); i++ {
									if cleanWord[i] > 127 {
										isASCIIPath = false
										break
									}
								}
								if isASCIIPath {
									if strings.HasSuffix(cleanWord, "/") || strings.HasSuffix(cleanWord, `\`) {
										params["dir"] = cleanWord
										break
									} else if filepath.Ext(cleanWord) != "" {
										params["path"] = cleanWord
										break
									} else {
										params["dir"] = cleanWord
										break
									}
								}
							}
						}

						// 4. Embedded path fallback (handles CJK/no-space input like "分析一下中文文档docs/PRD_CN.md")
						if _, hasDir := params["dir"]; !hasDir {
							if _, hasPath := params["path"]; !hasPath {
								embeddedPathRe := regexp.MustCompile(`[a-zA-Z0-9_.\-]+(?:/[a-zA-Z0-9_.\-]+)+`)
								for _, cand := range embeddedPathRe.FindAllString(cleaned, -1) {
									if fi, err := os.Stat(cand); err == nil {
										if fi.IsDir() {
											params["dir"] = cand
										} else {
											params["path"] = cand
										}
										break
									}
								}
							}
						}
					}
				}
			}
		}
	}

	// 6. Path and URI normalization: resolve relative filesystem paths against Central Brain gateway CWD.
	normalizeEnvelopePaths(params)

	// 7. Optional config-driven fallback (strictly from configuration, NEVER hardcoded)
	if targetCap == "" && len(defaultFallback) > 0 && defaultFallback[0] != "" {
		targetCap = defaultFallback[0]
	}

	// If no structured parameters, pass remaining text as msg
	if len(params) == 0 && cleaned != "" {
		params["msg"] = cleaned
	}

	return targetCap, params
}

// normalizeEnvelopePaths converts any relative filesystem paths in parameters into absolute paths
// based on Central Brain gateway CWD. CAS URIs (sub://) and remote URLs (http://, https://) remain unchanged.
// For targets without extensions or with mismatched parameter keys, it inspects os.Stat to determine
// whether the target is a directory before opening as a file.
func normalizeEnvelopePaths(params map[string]any) {
	if params == nil {
		return
	}
	for _, key := range []string{"path", "dir", "directory", "file", "doc"} {
		if val, exists := params[key].(string); exists && val != "" {
			if strings.HasPrefix(val, "sub://") {
				params["uri"] = val
				delete(params, key)
			} else if strings.HasPrefix(val, "http://") || strings.HasPrefix(val, "https://") {
				params["url"] = val
				delete(params, key)
			} else {
				cleanVal, _ := strings.CutPrefix(val, "file://")
				absVal := cleanVal
				if !filepath.IsAbs(cleanVal) {
					if abs, err := filepath.Abs(cleanVal); err == nil {
						absVal = abs
					}
				}

				// Dynamically inspect target to classify as directory or file if it exists
				if fi, err := os.Stat(absVal); err == nil {
					delete(params, key)
					if fi.IsDir() {
						params["dir"] = absVal
					} else {
						params["path"] = absVal
					}
					continue
				}

				delete(params, key)
				if key == "directory" || key == "folder" || key == "doc" {
					params["dir"] = absVal
				} else {
					params[key] = absVal
				}
			}
		}
	}
}

// normalizeParamKey maps flag variants to standard compact parameter names.
func normalizeParamKey(k string) string {
	lower := strings.ToLower(k)
	switch lower {
	case "doc", "dir", "directory", "folder":
		return "dir"
	case "path", "file":
		return "path"
	case "uri":
		return "uri"
	case "loc", "location", "city":
		return "loc"
	case "u", "unit":
		return "unit"
	case "url", "link":
		return "url"
	case "msg", "text", "content", "prompt":
		return "msg"
	case "log", "logs":
		return "log"
	default:
		return lower
	}
}

// formatStepReply formats the step result into a readable assistant message in a domain-agnostic manner.
func formatStepReply(result *protocol.StepResult, targetCap string) string {
	if result == nil {
		return "Execution returned nil result."
	}
	output := strings.TrimSpace(result.OutputMessage)
	if output == "" {
		if result.Status == "SUCCESS" {
			return fmt.Sprintf("Capability '%s' executed successfully (Status: SUCCESS).", targetCap)
		}
		return fmt.Sprintf("Execution completed with status: %s.", result.Status)
	}
	return output
}

//go:embed web/index.html
var defaultDashboardHTML []byte

//go:embed web/favicon.ico
var defaultFaviconICO []byte

func (s *HTTPServer) handleIndex(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// If a custom or local file exists on disk, serve it dynamically (for development hot reload)
	if diskContent, err := os.ReadFile("pkg/server/web/index.html"); err == nil {
		_, _ = w.Write(diskContent)
		return
	}
	_, _ = w.Write(defaultDashboardHTML)
}

func (s *HTTPServer) handleFavicon(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "image/x-icon")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	if diskContent, err := os.ReadFile("pkg/server/web/favicon.ico"); err == nil {
		_, _ = w.Write(diskContent)
		return
	}
	_, _ = w.Write(defaultFaviconICO)
}

var (
	validArmIDRegex  = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{1,63}$`)
	validCapTagRegex = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)
	allowedWebTools  = map[string]bool{
		"read_file":  true,
		"write_file": true,
		"list_dir":   true,
		"env_info":   true,
	}
)

type mountGenericArmRequest struct {
	ArmID          string                   `json:"arm_id"`
	RoleName       string                   `json:"role_name"`
	CapabilityTags []string                 `json:"capability_tags"`
	SLMModel       string                   `json:"slm_model,omitempty"`
	SLMEndpoint    string                   `json:"slm_endpoint,omitempty"`
	Tools          []string                 `json:"tools,omitempty"`
	MCPServers     []config.MCPServerConfig `json:"mcp_servers,omitempty"`
	Env            map[string]string        `json:"env,omitempty"`
	AgentPrompt    string                   `json:"agent_prompt,omitempty"`
	SkillName      string                   `json:"skill_name,omitempty"`
	SkillPrompt    string                   `json:"skill_prompt,omitempty"`
	Persist        bool                     `json:"persist,omitempty"`
	AuthKey        string                   `json:"auth_key,omitempty"`
}

func (s *HTTPServer) handleMountGenericArm(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost && r.Method != http.MethodPut {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req mountGenericArmRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid JSON payload", http.StatusBadRequest)
		return
	}
	if !s.checkArmAuth(r, req.AuthKey) {
		http.Error(w, "unauthorized: invalid or missing arm admission key", http.StatusUnauthorized)
		return
	}
	req.ArmID = strings.TrimSpace(req.ArmID)
	if !validArmIDRegex.MatchString(req.ArmID) {
		http.Error(w, "invalid arm_id: must be 2-64 chars matching [a-zA-Z0-9_-]", http.StatusBadRequest)
		return
	}
	if len(req.CapabilityTags) == 0 {
		http.Error(w, "at least one capability_tag is required", http.StatusBadRequest)
		return
	}
	for _, capTag := range req.CapabilityTags {
		if !validCapTagRegex.MatchString(capTag) {
			http.Error(w, fmt.Sprintf("invalid capability tag %q", capTag), http.StatusBadRequest)
			return
		}
	}
	if len(req.MCPServers) > 0 && !s.config.AllowWebMCP {
		http.Error(w, "mcp_servers injection via Web UI is disabled by server security policy", http.StatusForbidden)
		return
	}

	var toolBindings []config.ToolBindingConfig
	enabledTrue := true
	for _, tName := range req.Tools {
		tName = strings.TrimSpace(tName)
		if tName == "" {
			continue
		}
		if !allowedWebTools[tName] {
			http.Error(w, fmt.Sprintf("tool %q is not in Web UI allowlist", tName), http.StatusBadRequest)
			return
		}
		toolBindings = append(toolBindings, config.ToolBindingConfig{Name: tName, Enabled: &enabledTrue})
	}

	if wsRoot, ok := req.Env["WORKSPACE_ROOT"]; ok && strings.Contains(wsRoot, "..") {
		http.Error(w, "WORKSPACE_ROOT cannot contain '..' traversal segments", http.StatusBadRequest)
		return
	}

	var slmProf *config.SLMProfileConfig
	if req.SLMModel != "" && req.SLMModel != "none" {
		endpoint := req.SLMEndpoint
		if endpoint == "" {
			endpoint = "http://localhost:11434"
		}
		slmProf = &config.SLMProfileConfig{
			Engine:   "ollama",
			Model:    req.SLMModel,
			Endpoint: endpoint,
		}
	}

	var inlineSkills []protocol.SkillManifest
	if strings.TrimSpace(req.SkillPrompt) != "" {
		skillName := strings.TrimSpace(req.SkillName)
		if skillName == "" {
			skillName = req.ArmID + "_skill"
		}
		inlineSkills = append(inlineSkills, protocol.SkillManifest{
			ID:           strings.ReplaceAll(strings.ToLower(skillName), " ", "_"),
			Name:         skillName,
			Category:     "custom/web-injected",
			Description:  req.RoleName,
			SystemPrompt: req.SkillPrompt,
			Version:      "1.0.0",
		})
	}

	manifest, handler, err := generic.NewGenericArm(r.Context(), generic.GenericArmConfig{
		ArmID: req.ArmID,
		WorkloadCfg: config.ArmWorkloadConfig{
			Driver:         "generic",
			CapabilityTags: req.CapabilityTags,
			Tools:          toolBindings,
			MCPServers:     req.MCPServers,
			Env:            req.Env,
		},
		SLMProfile:   slmProf,
		AgentPrompt:  req.AgentPrompt,
		SkillPrompts: inlineSkills,
		TTL:          time.Hour,
	}, s.substrate, s.finops)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if req.RoleName != "" {
		manifest.RoleName = req.RoleName
	}

	// Subscribe handler on nervous bus
	if b, ok := s.bus.(interface{ Subscribe(string, bus.MessageHandler) }); ok {
		for _, capTag := range manifest.CapabilityTags {
			b.Subscribe(capTag, handler)
		}
	} else if b, ok := s.bus.(interface{ Subscribe(string, bus.MessageHandler) error }); ok {
		for _, capTag := range manifest.CapabilityTags {
			if err := b.Subscribe(capTag, handler); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
		}
	}

	// Register arm manifest on ring registry
	if reg, ok := s.registry.(interface{ RegisterArm(*protocol.ArmManifest) error }); ok {
		if err := reg.RegisterArm(manifest); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}

	// Maintain heartbeat for mounted arm
	s.mu.Lock()
	if prevCancel, exists := s.mountedArms[manifest.ArmID]; exists {
		prevCancel()
	}
	hbCtx, hbCancel := context.WithCancel(context.Background())
	s.mountedArms[manifest.ArmID] = hbCancel
	s.mu.Unlock()

	if reg, ok := s.registry.(interface{ Heartbeat(string, int, string) error }); ok {
		armID := manifest.ArmID
		go func() {
			tick := time.NewTicker(2 * time.Second)
			defer tick.Stop()
			for {
				select {
				case <-hbCtx.Done():
					return
				case <-tick.C:
					_ = reg.Heartbeat(armID, 0, "HEALTHY")
				}
			}
		}()
	}

	// Optional persistence under workspace arms/<arm_id>/
	persistedPath := ""
	if req.Persist {
		armDir := filepath.Join(s.config.WorkspaceArmsDir, req.ArmID)
		if err := os.MkdirAll(armDir, 0755); err == nil {
			persistedPath = armDir
			if strings.TrimSpace(req.AgentPrompt) != "" {
				_ = os.WriteFile(filepath.Join(armDir, "AGENT.md"), []byte(req.AgentPrompt), 0644)
			}
			var sb strings.Builder
			sb.WriteString("arm:\n")
			sb.WriteString(fmt.Sprintf("  id: %q\n", manifest.ArmID))
			sb.WriteString(fmt.Sprintf("  role_name: %q\n", manifest.RoleName))
			sb.WriteString("  runtime_adapter: \"slm-ganglion\"\n")
			sb.WriteString("capabilities:\n")
			for _, c := range manifest.CapabilityTags {
				sb.WriteString(fmt.Sprintf("  - name: %q\n", c))
			}
			if len(toolBindings) > 0 {
				sb.WriteString("tools:\n")
				for _, tb := range toolBindings {
					sb.WriteString(fmt.Sprintf("  - name: %q\n    enabled: true\n", tb.Name))
				}
			}
			if len(inlineSkills) > 0 {
				skillDir := filepath.Join(armDir, "skills", inlineSkills[0].ID)
				_ = os.MkdirAll(skillDir, 0755)
				_ = os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(inlineSkills[0].SystemPrompt), 0644)
				sb.WriteString("skills:\n")
				sb.WriteString(fmt.Sprintf("  - id: %q\n    name: %q\n    file: \"skills/%s/SKILL.md\"\n", inlineSkills[0].ID, inlineSkills[0].Name, inlineSkills[0].ID))
			}
			_ = os.WriteFile(filepath.Join(armDir, "arm.yaml"), []byte(sb.String()), 0644)
		}
	}

	s.BroadcastEvent(SystemEvent{
		Type:    "ARM_MOUNTED",
		Source:  "web-ui",
		Target:  manifest.ArmID,
		Details: fmt.Sprintf("Hot-mounted generic arm %s (%v)", manifest.ArmID, manifest.CapabilityTags),
	})

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status":         "MOUNTED",
		"arm_id":         manifest.ArmID,
		"persisted_path": persistedPath,
		"manifest":       manifest,
	})
}

func (s *HTTPServer) handleUnmountGenericArm(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost && r.Method != http.MethodDelete {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ArmID   string `json:"arm_id"`
		AuthKey string `json:"auth_key"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if !s.checkArmAuth(r, req.AuthKey) {
		http.Error(w, "unauthorized: invalid or missing arm admission key", http.StatusUnauthorized)
		return
	}
	armID := strings.TrimSpace(req.ArmID)
	if armID == "" {
		armID = strings.TrimSpace(r.URL.Query().Get("arm_id"))
	}
	if armID == "" {
		http.Error(w, "arm_id is required", http.StatusBadRequest)
		return
	}

	s.mu.Lock()
	if cancel, ok := s.mountedArms[armID]; ok {
		cancel()
		delete(s.mountedArms, armID)
	}
	if s.runtimeCfg != nil && s.runtimeCfg.Arms != nil {
		delete(s.runtimeCfg.Arms, armID)
	}
	s.mu.Unlock()

	if reg, ok := s.registry.(interface{ Heartbeat(string, int, string) error }); ok {
		_ = reg.Heartbeat(armID, 0, "OFFLINE")
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"status": "UNMOUNTED", "arm_id": armID})
}

// routeViaFrontier uses Octo-Brain's FrontierClient to semantically match natural language
// (in any language) against currently registered edge arm capabilities.
func (s *HTTPServer) routeViaFrontier(ctx context.Context, userText string, existingParams map[string]any) (string, map[string]any) {
	s.mu.RLock()
	fc := s.frontier
	s.mu.RUnlock()
	if fc == nil || s.registry == nil {
		return "", existingParams
	}

	activeArms := s.registry.ListHealthyArms()
	if len(activeArms) == 0 {
		return "", existingParams
	}

	var catalog strings.Builder
	validCaps := make(map[string]string)
	for _, arm := range activeArms {
		for _, capTag := range arm.CapabilityTags {
			validCaps[strings.ToLower(capTag)] = capTag
			catalog.WriteString(fmt.Sprintf("- capability: %q (arm: %s, role: %s)\n", capTag, arm.ArmID, arm.RoleName))
		}
		for _, sk := range arm.Skills {
			catalog.WriteString(fmt.Sprintf("  skill: %s - %s\n", sk.Name, sk.Description))
		}
	}

	paramsJSON, _ := json.Marshal(existingParams)
	sysPrompt := "You are Octo-Brain's semantic router. Match the user's request (in any language, e.g. Chinese or English) to the best active edge arm capability.\n" +
		"Do NOT refuse or ask for file contents—the edge arm will read the file/URL/directory itself.\n" +
		"Reply ONLY with a single JSON object: {\"target_capability\":\"<capability_from_list_or_empty>\",\"parameters\":{}}.\n" +
		"Active Capabilities:\n" + catalog.String() +
		"Extracted Parameters: " + string(paramsJSON)

	reply, _, err := fc.Complete(ctx, sysPrompt, userText, 0.0)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[Octo-Brain] frontier semantic routing failed: %v\n", err)
		return "", existingParams
	}
	if strings.TrimSpace(reply) == "" {
		return "", existingParams
	}

	cleaned := strings.TrimSpace(reply)
	if start := strings.Index(cleaned, "<think>"); start != -1 {
		if end := strings.Index(cleaned[start:], "</think>"); end != -1 {
			cleaned = strings.TrimSpace(cleaned[:start] + cleaned[start+end+len("</think>"):])
		}
	}
	cleaned = strings.TrimPrefix(cleaned, "```json")
	cleaned = strings.TrimPrefix(cleaned, "```")
	cleaned = strings.TrimSuffix(cleaned, "```")
	cleaned = strings.TrimSpace(cleaned)
	if objStart := strings.Index(cleaned, "{"); objStart != -1 {
		if objEnd := strings.LastIndex(cleaned, "}"); objEnd > objStart {
			cleaned = cleaned[objStart : objEnd+1]
		}
	}

	var decision struct {
		TargetCapability string         `json:"target_capability"`
		Parameters       map[string]any `json:"parameters"`
	}
	if err := json.Unmarshal([]byte(cleaned), &decision); err != nil {
		fmt.Fprintf(os.Stderr, "[Octo-Brain] router JSON parse failed (%v), raw reply: %s\n", err, reply)
		return "", existingParams
	}
	canonical, ok := validCaps[strings.ToLower(strings.TrimSpace(decision.TargetCapability))]
	if !ok {
		if decision.TargetCapability != "" {
			fmt.Fprintf(os.Stderr, "[Octo-Brain] router returned unknown capability %q\n", decision.TargetCapability)
		}
		return "", existingParams
	}

	merged := make(map[string]any)
	for k, v := range decision.Parameters {
		merged[normalizeParamKey(k)] = v
	}
	for k, v := range existingParams {
		merged[k] = v
	}
	if _, hasMsg := merged["msg"]; !hasMsg {
		merged["msg"] = userText
	}
	return canonical, merged
}

// SetRuntimeConfig attaches the active runtime configuration so the Web UI can inspect and update it.
func (s *HTTPServer) SetRuntimeConfig(cfg *config.Config) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.runtimeCfg = cfg
}

func (s *HTTPServer) handleConfig(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.mu.RLock()
		cfg := s.runtimeCfg
		admKeyConfigured := s.config.ArmAdmissionKey != ""
		s.mu.RUnlock()
		if cfg == nil {
			cfg = &config.Config{}
		}
		apiKeySet := cfg.Brain.FrontierAPIKeyEnv != "" && os.Getenv(cfg.Brain.FrontierAPIKeyEnv) != ""
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"profile":                      cfg.Profile,
			"arm_admission_key_configured": admKeyConfigured,
			"system": map[string]any{
				"profile":          cfg.Profile,
				"ring_type":        cfg.Ring.RegistryType,
				"substrate_type":   cfg.Substrate.Type,
				"bus_type":         cfg.Bus.Type,
				"sandbox_provider": cfg.Sandbox.Provider,
				"allow_web_mcp":    s.config.AllowWebMCP,
			},
			"frontier": map[string]any{
				"provider":           cfg.Brain.FrontierProvider,
				"base_url":           cfg.Brain.FrontierBaseURL,
				"model":              cfg.Brain.FrontierModel,
				"api_key_env":        cfg.Brain.FrontierAPIKeyEnv,
				"api_key_configured": apiKeySet,
				"temperature":        cfg.Brain.FrontierTemperature,
			},
			"arm_discovery": cfg.ArmDiscovery,
			"slm_catalog":   cfg.SLMCatalog,
			"arms_manager":  cfg.ArmsManager,
			"arms":          cfg.Arms,
		})

	case http.MethodPost:
		var req struct {
			Frontier *struct {
				Provider    string   `json:"provider"`
				BaseURL     string   `json:"base_url"`
				Model       string   `json:"model"`
				APIKey      string   `json:"api_key"`
				APIKeyEnv   string   `json:"api_key_env"`
				Temperature *float64 `json:"temperature"`
			} `json:"frontier,omitempty"`
			ArmDiscovery    *config.ArmDiscoveryConfig `json:"arm_discovery,omitempty"`
			SLMCatalog      *config.SLMCatalogConfig   `json:"slm_catalog,omitempty"`
			ArmAdmissionKey *string                    `json:"arm_admission_key,omitempty"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid JSON payload", http.StatusBadRequest)
			return
		}

		s.mu.Lock()
		if s.runtimeCfg == nil {
			s.runtimeCfg = &config.Config{}
		}
		if req.ArmAdmissionKey != nil {
			s.config.ArmAdmissionKey = strings.TrimSpace(*req.ArmAdmissionKey)
		}
		if req.ArmDiscovery != nil {
			s.runtimeCfg.ArmDiscovery = *req.ArmDiscovery
		}
		if req.SLMCatalog != nil {
			s.runtimeCfg.SLMCatalog = *req.SLMCatalog
		}
		if req.Frontier != nil {
			if req.Frontier.Provider != "" {
				s.runtimeCfg.Brain.FrontierProvider = req.Frontier.Provider
			}
			if req.Frontier.BaseURL != "" {
				s.runtimeCfg.Brain.FrontierBaseURL = req.Frontier.BaseURL
			}
			if req.Frontier.Model != "" {
				s.runtimeCfg.Brain.FrontierModel = req.Frontier.Model
			}
			if req.Frontier.APIKeyEnv != "" {
				s.runtimeCfg.Brain.FrontierAPIKeyEnv = req.Frontier.APIKeyEnv
			}
			if req.Frontier.Temperature != nil {
				s.runtimeCfg.Brain.FrontierTemperature = *req.Frontier.Temperature
			}
			if s.runtimeCfg.Brain.FrontierBaseURL != "" && s.runtimeCfg.Brain.FrontierModel != "" {
				apiKey := req.Frontier.APIKey
				if apiKey == "" && s.runtimeCfg.Brain.FrontierAPIKeyEnv != "" {
					apiKey = os.Getenv(s.runtimeCfg.Brain.FrontierAPIKeyEnv)
				}
				baseURL := strings.TrimRight(s.runtimeCfg.Brain.FrontierBaseURL, "/")
				isOllama := strings.EqualFold(s.runtimeCfg.Brain.FrontierProvider, "ollama")
				if isOllama && !strings.HasSuffix(baseURL, "/v1") {
					baseURL += "/v1"
				}
				s.frontier = brain.NewFrontierClient(brain.FrontierClientConfig{
					BaseURL:         baseURL,
					Model:           s.runtimeCfg.Brain.FrontierModel,
					APIKey:          apiKey,
					Timeout:         60 * time.Second,
					DisableThinking: isOllama,
				})
			}
		}
		s.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "UPDATED"})

	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

// estimateTaskBudget scales execution timeout dynamically with directory file count or file size
// so large Map-Reduce workloads are not prematurely cancelled by a fixed short timeout.
func estimateTaskBudget(targetCap string, params map[string]any) (time.Duration, string) {
	const minBudget = 120 * time.Second
	const maxBudget = 900 * time.Second

	if params != nil {
		dirPath, _ := params["dir"].(string)
		if dirPath == "" {
			dirPath, _ = params["directory"].(string)
		}
		if dirPath != "" {
			fileCount := 0
			var totalBytes int64
			_ = filepath.Walk(dirPath, func(p string, info os.FileInfo, err error) error {
				if err != nil || info == nil {
					return nil
				}
				if info.IsDir() {
					name := info.Name()
					if strings.HasPrefix(name, ".") || name == "vendor" || name == "node_modules" || name == "bin" {
						return filepath.SkipDir
					}
					return nil
				}
				ext := strings.ToLower(filepath.Ext(p))
				if ext == ".md" || ext == ".txt" || ext == ".yaml" || ext == ".yml" {
					fileCount++
					totalBytes += info.Size()
				}
				return nil
			})
			if fileCount > 0 {
				chunks := int(totalBytes/3500) + fileCount
				budget := 30*time.Second + time.Duration(fileCount)*25*time.Second + time.Duration(chunks)*10*time.Second
				if budget < minBudget {
					budget = minBudget
				}
				if budget > maxBudget {
					budget = maxBudget
				}
				return budget, fmt.Sprintf("Directory workload: %d files (%d KB), dynamic budget %ds", fileCount, totalBytes/1024, int(budget.Seconds()))
			}
		}

		filePath, _ := params["path"].(string)
		if filePath != "" {
			if fi, err := os.Stat(filePath); err == nil && !fi.IsDir() {
				chunks := int(fi.Size()/3500) + 1
				budget := 60*time.Second + time.Duration(chunks)*30*time.Second
				if budget < minBudget {
					budget = minBudget
				}
				if budget > maxBudget {
					budget = maxBudget
				}
				return budget, fmt.Sprintf("File workload: %d KB (~%d chunks), dynamic budget %ds", fi.Size()/1024, chunks, int(budget.Seconds()))
			}
		}
	}
	return minBudget, fmt.Sprintf("Standard workload (%s), budget %ds", targetCap, int(minBudget.Seconds()))
}

// extractThinkingAndReply separates execution trace / degradation notices into a collapsible thinking block
// while keeping the formal result clean and high-contrast.
func extractThinkingAndReply(result *protocol.StepResult, targetCap, estimateDesc string, elapsed time.Duration) (thinking string, reply string, hasWarning bool) {
	var trace []string
	trace = append(trace, fmt.Sprintf("Routed capability: %s", targetCap))
	if estimateDesc != "" {
		trace = append(trace, estimateDesc)
	}
	trace = append(trace, fmt.Sprintf("Elapsed: %s", elapsed.Round(time.Millisecond)))

	if result != nil && result.Metadata != nil {
		if w, ok := result.Metadata["worker_id"]; ok {
			trace = append(trace, fmt.Sprintf("Worker: %v", w))
		}
		if eng, ok := result.Metadata["engine"]; ok {
			trace = append(trace, fmt.Sprintf("Engine: %v", eng))
		}
		if tier, ok := result.Metadata["resolution_tier"]; ok {
			trace = append(trace, fmt.Sprintf("Resolution tier: %v", tier))
		}
		if tools, ok := result.Metadata["tools_invoked"]; ok {
			trace = append(trace, fmt.Sprintf("Tools invoked: %v", tools))
		}
		if slmErr, ok := result.Metadata["slm_error"]; ok {
			hasWarning = true
			trace = append(trace, fmt.Sprintf("SLM notice: %v", slmErr))
		}
		if warn, ok := result.Metadata["mcp_init_warnings"]; ok {
			hasWarning = true
			trace = append(trace, fmt.Sprintf("MCP warnings: %v", warn))
		}
	}

	rawReply := formatStepReply(result, targetCap)
	var cleanLines []string
	for _, line := range strings.Split(rawReply, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.Contains(trimmed, "[Notice: Local SLM") {
			hasWarning = true
			trace = append(trace, strings.TrimPrefix(trimmed, "• "))
			continue
		}
		cleanLines = append(cleanLines, line)
	}

	reply = strings.TrimSpace(strings.Join(cleanLines, "\n"))
	if reply == "" {
		reply = rawReply
	}
	thinking = strings.Join(trace, "\n")
	return thinking, reply, hasWarning
}

func (s *HTTPServer) checkArmAuth(r *http.Request, bodyKey string) bool {
	s.mu.RLock()
	required := s.config.ArmAdmissionKey
	s.mu.RUnlock()
	if required == "" {
		return true
	}
	headerKey := strings.TrimSpace(r.Header.Get("X-Octpex-Arm-Key"))
	if headerKey != "" && headerKey == required {
		return true
	}
	return bodyKey != "" && bodyKey == required
}

func (s *HTTPServer) handleModels(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	switch r.Method {
	case http.MethodGet:
		s.mu.RLock()
		cfg := s.runtimeCfg
		if cfg == nil {
			cfg = &config.Config{}
		}
		var list []map[string]any
		// 1. Active Frontier Brain model (if not already listed in LLMProviders)
		activeModelID := ""
		if cfg.Brain.FrontierModel != "" {
			matched := false
			for id, p := range cfg.LLMProviders {
				if p.Model == cfg.Brain.FrontierModel && p.BaseURL == cfg.Brain.FrontierBaseURL {
					activeModelID = id
					matched = true
					break
				}
			}
			if !matched {
				hasKey := s.modelAPIKeys["__active_brain__"] != "" || (cfg.Brain.FrontierAPIKeyEnv != "" && os.Getenv(cfg.Brain.FrontierAPIKeyEnv) != "")
				list = append(list, map[string]any{
					"id":                 "active-frontier",
					"tier":               "brain",
					"provider":           cfg.Brain.FrontierProvider,
					"model":              cfg.Brain.FrontierModel,
					"base_url":           cfg.Brain.FrontierBaseURL,
					"api_key_env":        cfg.Brain.FrontierAPIKeyEnv,
					"api_key_configured": hasKey,
					"is_active":          true,
					"purpose":            "Central Brain Frontier Reasoning",
				})
			}
		}
		for id, p := range cfg.LLMProviders {
			hasKey := s.modelAPIKeys["brain:"+id] != "" || (p.APIKeyEnv != "" && os.Getenv(p.APIKeyEnv) != "")
			list = append(list, map[string]any{
				"id":                 id,
				"tier":               "brain",
				"provider":           p.Provider,
				"model":              p.Model,
				"base_url":           p.BaseURL,
				"api_key_env":        p.APIKeyEnv,
				"api_key_configured": hasKey,
				"is_active":          id == activeModelID,
				"purpose":            p.Purpose,
			})
		}
		// 2. Edge SLM Catalog models
		for id, p := range cfg.SLMCatalog.Profiles {
			hasKey := s.modelAPIKeys["slm:"+id] != ""
			list = append(list, map[string]any{
				"id":                 id,
				"tier":               "slm",
				"provider":           p.Engine,
				"model":              p.Model,
				"base_url":           p.ResolveBaseURL(),
				"api_key_configured": hasKey,
				"is_active":          id == cfg.SLMCatalog.DefaultSLM,
				"purpose":            p.Purpose,
			})
		}
		s.mu.RUnlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"models": list})

	case http.MethodPost:
		var req struct {
			ID        string `json:"id"`
			Tier      string `json:"tier"` // "brain" or "slm"
			Provider  string `json:"provider"`
			Model     string `json:"model"`
			BaseURL   string `json:"base_url"`
			APIKey    string `json:"api_key"`
			APIKeyEnv string `json:"api_key_env"`
			Purpose   string `json:"purpose"`
			SetActive bool   `json:"set_active"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid JSON payload", http.StatusBadRequest)
			return
		}
		req.ID = strings.TrimSpace(req.ID)
		req.Model = strings.TrimSpace(req.Model)
		if req.ID == "" || req.Model == "" {
			http.Error(w, "id and model are required", http.StatusBadRequest)
			return
		}
		if req.Tier != "brain" && req.Tier != "slm" {
			http.Error(w, "tier must be 'brain' or 'slm'", http.StatusBadRequest)
			return
		}

		s.mu.Lock()
		if s.runtimeCfg == nil {
			s.runtimeCfg = &config.Config{}
		}
		if req.Tier == "brain" {
			if s.runtimeCfg.LLMProviders == nil {
				s.runtimeCfg.LLMProviders = make(map[string]config.LLMProviderConfig)
			}
			s.runtimeCfg.LLMProviders[req.ID] = config.LLMProviderConfig{
				Provider:  req.Provider,
				BaseURL:   req.BaseURL,
				APIKeyEnv: req.APIKeyEnv,
				Model:     req.Model,
				Purpose:   req.Purpose,
			}
			if req.APIKey != "" {
				s.modelAPIKeys["brain:"+req.ID] = req.APIKey
			}
			if req.SetActive || s.runtimeCfg.Brain.FrontierModel == "" {
				s.runtimeCfg.Brain.FrontierProvider = req.Provider
				s.runtimeCfg.Brain.FrontierBaseURL = req.BaseURL
				s.runtimeCfg.Brain.FrontierModel = req.Model
				s.runtimeCfg.Brain.FrontierAPIKeyEnv = req.APIKeyEnv
				apiKey := req.APIKey
				if apiKey == "" {
					apiKey = s.modelAPIKeys["brain:"+req.ID]
				}
				if apiKey == "" && req.APIKeyEnv != "" {
					apiKey = os.Getenv(req.APIKeyEnv)
				}
				if apiKey != "" {
					s.modelAPIKeys["__active_brain__"] = apiKey
				}
				baseURL := strings.TrimRight(req.BaseURL, "/")
				isOllama := strings.EqualFold(req.Provider, "ollama")
				if isOllama && baseURL != "" && !strings.HasSuffix(baseURL, "/v1") {
					baseURL += "/v1"
				}
				if baseURL != "" {
					s.frontier = brain.NewFrontierClient(brain.FrontierClientConfig{
						BaseURL:         baseURL,
						Model:           req.Model,
						APIKey:          apiKey,
						Timeout:         60 * time.Second,
						DisableThinking: isOllama,
					})
				}
			}
		} else {
			if s.runtimeCfg.SLMCatalog.Profiles == nil {
				s.runtimeCfg.SLMCatalog.Profiles = make(map[string]config.SLMProfileConfig)
			}
			engine := req.Provider
			if engine == "" {
				engine = "ollama"
			}
			s.runtimeCfg.SLMCatalog.Profiles[req.ID] = config.SLMProfileConfig{
				Engine:  engine,
				BaseURL: req.BaseURL,
				Model:   req.Model,
				Purpose: req.Purpose,
			}
			if req.APIKey != "" {
				s.modelAPIKeys["slm:"+req.ID] = req.APIKey
			}
			if req.SetActive || s.runtimeCfg.SLMCatalog.DefaultSLM == "" {
				s.runtimeCfg.SLMCatalog.DefaultSLM = req.ID
			}
		}
		s.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "SAVED", "id": req.ID, "tier": req.Tier})

	case http.MethodDelete:
		id := strings.TrimSpace(r.URL.Query().Get("id"))
		tier := strings.TrimSpace(r.URL.Query().Get("tier"))
		if id == "" {
			http.Error(w, "id is required", http.StatusBadRequest)
			return
		}
		s.mu.Lock()
		if s.runtimeCfg != nil {
			if tier == "slm" {
				delete(s.runtimeCfg.SLMCatalog.Profiles, id)
				delete(s.modelAPIKeys, "slm:"+id)
				if s.runtimeCfg.SLMCatalog.DefaultSLM == id {
					s.runtimeCfg.SLMCatalog.DefaultSLM = ""
				}
			} else {
				delete(s.runtimeCfg.LLMProviders, id)
				delete(s.modelAPIKeys, "brain:"+id)
			}
		}
		s.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "DELETED", "id": id})

	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *HTTPServer) handleArmsCRUD(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	switch r.Method {
	case http.MethodGet:
		var healthy []*protocol.ArmManifest
		if s.registry != nil {
			healthy = s.registry.ListHealthyArms()
		}
		healthyMap := make(map[string]*protocol.ArmManifest)
		for _, a := range healthy {
			healthyMap[a.ArmID] = a
		}

		s.mu.RLock()
		cfg := s.runtimeCfg
		s.mu.RUnlock()

		var rows []map[string]any
		seen := make(map[string]bool)
		if cfg != nil {
			for name, wCfg := range cfg.Arms {
				seen[name] = true
				status := "STOPPED"
				caps := wCfg.CapabilityTags
				roleName := name
				endpoint := wCfg.Endpoint
				if live, ok := healthyMap[name]; ok {
					status = live.Telemetry.Status
					if len(live.CapabilityTags) > 0 {
						caps = live.CapabilityTags
					}
					roleName = live.RoleName
					endpoint = live.Endpoint
				}
				rows = append(rows, map[string]any{
					"arm_id":          name,
					"role_name":       roleName,
					"driver":          wCfg.Driver,
					"slm_profile":     wCfg.SLMProfile,
					"capability_tags": caps,
					"endpoint":        endpoint,
					"status":          status,
					"active":          cfg.IsArmActive(name),
				})
			}
		}
		for _, live := range healthy {
			if seen[live.ArmID] {
				continue
			}
			rows = append(rows, map[string]any{
				"arm_id":          live.ArmID,
				"role_name":       live.RoleName,
				"driver":          live.RuntimeAdapter,
				"slm_profile":     live.SLMProfile.Model,
				"capability_tags": live.CapabilityTags,
				"endpoint":        live.Endpoint,
				"status":          live.Telemetry.Status,
				"active":          true,
			})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"arms": rows})

	case http.MethodPost, http.MethodPut:
		s.handleMountGenericArm(w, r)

	case http.MethodDelete:
		s.handleUnmountGenericArm(w, r)

	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *HTTPServer) resolveModelCredentials(id, tier, provider, baseURL, model, apiKey, apiKeyEnv string) (string, string, string, string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if id != "" && s.runtimeCfg != nil {
		if tier == "slm" {
			if p, ok := s.runtimeCfg.SLMCatalog.Profiles[id]; ok {
				if provider == "" {
					provider = p.Engine
				}
				if baseURL == "" {
					baseURL = p.ResolveBaseURL()
				}
				if model == "" {
					model = p.Model
				}
				if apiKey == "" {
					apiKey = s.modelAPIKeys["slm:"+id]
				}
			}
		} else {
			if id == "active-frontier" {
				if provider == "" {
					provider = s.runtimeCfg.Brain.FrontierProvider
				}
				if baseURL == "" {
					baseURL = s.runtimeCfg.Brain.FrontierBaseURL
				}
				if model == "" {
					model = s.runtimeCfg.Brain.FrontierModel
				}
				if apiKeyEnv == "" {
					apiKeyEnv = s.runtimeCfg.Brain.FrontierAPIKeyEnv
				}
				if apiKey == "" {
					apiKey = s.modelAPIKeys["__active_brain__"]
				}
			} else if p, ok := s.runtimeCfg.LLMProviders[id]; ok {
				if provider == "" {
					provider = p.Provider
				}
				if baseURL == "" {
					baseURL = p.BaseURL
				}
				if model == "" {
					model = p.Model
				}
				if apiKeyEnv == "" {
					apiKeyEnv = p.APIKeyEnv
				}
				if apiKey == "" {
					apiKey = s.modelAPIKeys["brain:"+id]
				}
			}
		}
	}
	if apiKey == "" && apiKeyEnv != "" {
		apiKey = os.Getenv(apiKeyEnv)
	}
	return provider, baseURL, model, apiKey
}

// handleTestModel sends a lightweight "Hi" probe to verify model connectivity and credentials.
func (s *HTTPServer) handleTestModel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ID        string `json:"id"`
		Tier      string `json:"tier"`
		Provider  string `json:"provider"`
		BaseURL   string `json:"base_url"`
		Model     string `json:"model"`
		APIKey    string `json:"api_key"`
		APIKeyEnv string `json:"api_key_env"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid JSON payload", http.StatusBadRequest)
		return
	}
	provider, baseURL, model, apiKey := s.resolveModelCredentials(req.ID, req.Tier, req.Provider, req.BaseURL, req.Model, req.APIKey, req.APIKeyEnv)
	if baseURL == "" || model == "" {
		http.Error(w, "base_url and model are required", http.StatusBadRequest)
		return
	}

	normURL := strings.TrimRight(baseURL, "/")
	isOllama := strings.EqualFold(provider, "ollama")
	if isOllama && !strings.HasSuffix(normURL, "/v1") {
		normURL += "/v1"
	}

	fc := brain.NewFrontierClient(brain.FrontierClientConfig{
		BaseURL:         normURL,
		Model:           model,
		APIKey:          apiKey,
		Timeout:         20 * time.Second,
		DisableThinking: isOllama,
	})

	started := time.Now()
	reply, _, err := fc.Complete(r.Context(), "Reply concisely.", "Hi", 0.0)
	latencyMs := time.Since(started).Milliseconds()

	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":     "FAILED",
			"latency_ms": latencyMs,
			"error":      err.Error(),
		})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status":     "OK",
		"latency_ms": latencyMs,
		"reply":      strings.TrimSpace(reply),
	})
}

// handleDiscoverModels queries the provider's model listing endpoint (/api/tags for Ollama, /models for OpenAI-compatible).
func (s *HTTPServer) handleDiscoverModels(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ID        string `json:"id"`
		Tier      string `json:"tier"`
		Provider  string `json:"provider"`
		BaseURL   string `json:"base_url"`
		APIKey    string `json:"api_key"`
		APIKeyEnv string `json:"api_key_env"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid JSON payload", http.StatusBadRequest)
		return
	}
	provider, baseURL, _, apiKey := s.resolveModelCredentials(req.ID, req.Tier, req.Provider, req.BaseURL, "", req.APIKey, req.APIKeyEnv)
	if baseURL == "" {
		http.Error(w, "base_url is required", http.StatusBadRequest)
		return
	}

	normURL := strings.TrimRight(baseURL, "/")
	isOllama := strings.EqualFold(provider, "ollama")
	targetURL := normURL + "/models"
	if isOllama {
		normURL = strings.TrimSuffix(normURL, "/v1")
		targetURL = normURL + "/api/tags"
	}

	httpReq, err := http.NewRequestWithContext(r.Context(), http.MethodGet, targetURL, nil)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if apiKey != "" {
		if strings.EqualFold(provider, "anthropic") {
			httpReq.Header.Set("x-api-key", apiKey)
			httpReq.Header.Set("anthropic-version", "2023-06-01")
		} else {
			httpReq.Header.Set("Authorization", "Bearer "+apiKey)
		}
	}

	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(httpReq)
	if err != nil {
		http.Error(w, fmt.Sprintf("discover request failed: %v", err), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		http.Error(w, fmt.Sprintf("provider returned HTTP %d", resp.StatusCode), http.StatusBadGateway)
		return
	}

	var discovered []string
	if isOllama {
		var tags struct {
			Models []struct {
				Name string `json:"name"`
			} `json:"models"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&tags); err == nil {
			for _, m := range tags.Models {
				if m.Name != "" {
					discovered = append(discovered, m.Name)
				}
			}
		}
	} else {
		var modelsResp struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&modelsResp); err == nil {
			for _, m := range modelsResp.Data {
				if m.ID != "" {
					discovered = append(discovered, m.ID)
				}
			}
		}
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"models": discovered})
}
