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
	"octpex/pkg/brain"
	"octpex/pkg/bus"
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
	bus         Publisher
	registry    Topology
	substrate   substrate.DataSubstrateSPI
	finops      *telemetry.FinOpsCollector
	frontier    *brain.FrontierClient
	httpSrv     *http.Server
	subscribers map[chan SystemEvent]bool
	eventsMu    sync.RWMutex
	mu          sync.RWMutex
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
	s := &HTTPServer{
		config:      cfg,
		bus:         bus,
		registry:    registry,
		substrate:   sub,
		finops:      finops,
		subscribers: make(map[chan SystemEvent]bool),
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleIndex)
	mux.HandleFunc("/api/v1/topology", s.handleTopology)
	mux.HandleFunc("/api/v1/finops", s.handleFinOps)
	mux.HandleFunc("/api/v1/dispatch", s.handleDispatch)
	mux.HandleFunc("/api/v1/events", s.handleEvents)
	mux.HandleFunc("/api/v1/register", s.handleRegister)
	mux.HandleFunc("/api/v1/heartbeat", s.handleHeartbeat)
	mux.HandleFunc("/api/v1/chat", s.handleChat)
	mux.HandleFunc("/api/v1/skills/tree", s.handleSkillTree)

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

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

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

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	result, err := s.bus.Publish(ctx, env)
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		replyText := fmt.Sprintf("Task dispatch failed: %v\n(Hint: Ensure an arm subscribing to '%s' capability is running and registered)", err, targetCap)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"role":  "assistant",
			"reply": replyText,
			"error": err.Error(),
		})
		return
	}

	replyText := formatStepReply(result, targetCap)

	_ = json.NewEncoder(w).Encode(map[string]any{
		"role":                  "assistant",
		"reply":                 replyText,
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
								// Path syntax fallback if not existing yet on disk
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

func (s *HTTPServer) handleIndex(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// If a custom or local file exists on disk, serve it dynamically (for development hot reload)
	if diskContent, err := os.ReadFile("pkg/server/web/index.html"); err == nil {
		_, _ = w.Write(diskContent)
		return
	}
	_, _ = w.Write(defaultDashboardHTML)
}
