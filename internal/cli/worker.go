package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"octpex/pkg/adapter"
	docdistiller "octpex/pkg/system_arms/doc_distiller"
	"octpex/pkg/system_arms/generic"
	"octpex/pkg/brain"
	"octpex/pkg/bus"
	"octpex/pkg/config"
	"octpex/pkg/gates"
	"octpex/pkg/protocol"
	"octpex/pkg/ring"
	"octpex/pkg/substrate"
	"octpex/pkg/telemetry"
)

// DocumentAnalysisReport is an alias for the independent docdistiller report.
type DocumentAnalysisReport = docdistiller.DocumentAnalysisReport
type ActionItem = docdistiller.ActionItem

// ArmMountOptions is retained for optional CLI overrides.
type ArmMountOptions struct {
	MountDocWorker bool
	MountLogWorker bool
}

// ArmDriver handles arm initialization given its workload configuration.
type ArmDriver func(ctx context.Context, instanceID string, workload config.ArmWorkloadConfig, sub substrate.DataSubstrateSPI, ttl time.Duration, costs *telemetry.FinOpsCollector, slm *config.SLMProfileConfig) (*protocol.ArmManifest, bus.MessageHandler, error)

var armDrivers = map[string]ArmDriver{}

// RegisterArmDriver registers a driver factory associated with a capability tag or driver key.
func RegisterArmDriver(key string, driver ArmDriver) {
	armDrivers[key] = driver
}

func init() {
	docDriver := func(ctx context.Context, instanceID string, workload config.ArmWorkloadConfig, sub substrate.DataSubstrateSPI, ttl time.Duration, costs *telemetry.FinOpsCollector, slm *config.SLMProfileConfig) (*protocol.ArmManifest, bus.MessageHandler, error) {
		var model string
		var baseURL string
		engine := "auto"

		if slm != nil {
			model = slm.Model
			baseURL = slm.ResolveBaseURL()
		} else if workload.SLMProfile == "none" {
			engine = "deterministic"
		}

		distillerCfg := docdistiller.Config{
			ArmID:        instanceID,
			Engine:       engine,
			Model:        model,
			BaseURL:      baseURL,
			ManifestPath: workload.ManifestPath,
			TTL:          ttl,
		}
		return docdistiller.NewDocumentDistillerArm(ctx, distillerCfg, sub, costs)
	}

	RegisterArmDriver("doc_distiller", docDriver)
	for _, capTag := range docdistiller.DeclaredCapabilities() {
		RegisterArmDriver(capTag, docDriver)
	}

	logDriver := func(ctx context.Context, instanceID string, workload config.ArmWorkloadConfig, sub substrate.DataSubstrateSPI, ttl time.Duration, costs *telemetry.FinOpsCollector, slm *config.SLMProfileConfig) (*protocol.ArmManifest, bus.MessageHandler, error) {
		return logProcessorWorker(ctx, instanceID, sub, ttl, costs)
	}

	RegisterArmDriver("log_processor", logDriver)

	// Generic driver: assembles any arm from arm.yaml + AGENT.md + SKILL.md + MCP servers + tools.
	// New arms require zero Go code: declare capabilities, skills, and tools in arm.yaml
	// and reference via driver: "generic" in configs/<profile>.yaml (or drop into arms/<id>/).
	genericDriver := func(ctx context.Context, instanceID string, workload config.ArmWorkloadConfig, sub substrate.DataSubstrateSPI, ttl time.Duration, costs *telemetry.FinOpsCollector, slm *config.SLMProfileConfig) (*protocol.ArmManifest, bus.MessageHandler, error) {
		return generic.NewGenericArm(ctx, generic.GenericArmConfig{
			ArmID:        instanceID,
			ManifestPath: workload.ManifestPath,
			WorkloadCfg:  workload,
			SLMProfile:   slm,
			TTL:          ttl,
		}, sub, costs)
	}

	RegisterArmDriver("generic", genericDriver)
	RegisterArmDriver("slm-ganglion", genericDriver)
	RegisterArmDriver("mcp-agent", genericDriver)
}

// MountConfiguredArms registers and mounts arms dynamically driven strictly by configuration
// plus any user-uploaded generic arms discovered across configured arm_discovery.paths.
// When arm_discovery.scan_interval_ms > 0, a background scanner periodically rescans all
// configured paths and hot-mounts newly uploaded arms until ctx is cancelled.
func MountConfiguredArms(ctx context.Context, cfg *config.Config, sub substrate.DataSubstrateSPI, busObj any, regObj any, costs *telemetry.FinOpsCollector, opts ...ArmMountOptions) error {
	mounted := make(map[string]bool)
	var mountedMu sync.Mutex

	mountOnce := func() error {
		mountedMu.Lock()
		defer mountedMu.Unlock()

		host, _ := os.Hostname()
		pid := os.Getpid()
		isDistributed := cfg.IsDistributed()

		if cfg.ArmDiscovery.IsEnabled() {
			paths := cfg.ArmDiscovery.Paths
			if len(paths) == 0 {
				paths = []string{"arms"}
			}
			for _, dir := range paths {
				discoverWorkspaceArms(dir, cfg)
			}
		}

		for armName, armWorkload := range cfg.Arms {
			if mounted[armName] || !cfg.IsArmActive(armName) {
				continue
			}

			instanceID := armName
			if armWorkload.InstanceID != "" {
				instanceID = armWorkload.InstanceID
			} else if isDistributed {
				instanceID = fmt.Sprintf("%s-%s-%d", armName, host, pid)
			}

			// Match registered driver by workload driver name or declared capability tags
			var driver ArmDriver
			if armWorkload.Driver != "" {
				driver = armDrivers[armWorkload.Driver]
			}
			if driver == nil {
				for _, tag := range armWorkload.CapabilityTags {
					if d, ok := armDrivers[tag]; ok {
						driver = d
						break
					}
				}
			}
			if driver == nil {
				// Workload without an in-tree native driver (e.g. external pod / remote microservice)
				continue
			}

			// Resolve sidecar SLM configuration dynamically from catalog
			slmProf, _ := cfg.ResolveSLMForArm(armName)

			manifest, handler, err := driver(ctx, instanceID, armWorkload, sub, cfg.Substrate.DefaultTTL, costs, slmProf)
			if err != nil {
				return fmt.Errorf("failed to mount arm %s: %w", instanceID, err)
			}

			if err := subscribeAndRegister(ctx, busObj, regObj, manifest, handler); err != nil {
				return err
			}
			mounted[armName] = true

			// Heartbeat maintainer for local in-process registry
			if localReg, ok := regObj.(*ring.CapabilityRegistry); ok {
				registeredID := manifest.ArmID
				go func() {
					tick := time.NewTicker(cfg.Ring.HeartbeatTTL / 2)
					defer tick.Stop()
					for {
						select {
						case <-ctx.Done():
							return
						case <-tick.C:
							_ = localReg.Heartbeat(registeredID, 0, "HEALTHY")
						}
					}
				}()
			}
		}
		return nil
	}

	if err := mountOnce(); err != nil {
		return err
	}

	if cfg.ArmDiscovery.IsEnabled() && cfg.ArmDiscovery.ScanIntervalMs > 0 {
		interval := time.Duration(cfg.ArmDiscovery.ScanIntervalMs) * time.Millisecond
		go func() {
			tick := time.NewTicker(interval)
			defer tick.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-tick.C:
					_ = mountOnce()
				}
			}
		}()
	}

	return nil
}

// discoverWorkspaceArms scans rootDir (e.g. "arms") for <arm-id>/arm.yaml manifests
// and injects undeclared generic arm workloads into cfg.Arms.
func discoverWorkspaceArms(rootDir string, cfg *config.Config) {
	entries, err := os.ReadDir(rootDir)
	if err != nil {
		return
	}
	if cfg.Arms == nil {
		cfg.Arms = make(map[string]config.ArmWorkloadConfig)
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		armName := entry.Name()
		if _, exists := cfg.Arms[armName]; exists {
			continue
		}
		for _, cand := range []string{"arm.yaml", "arm.yml", "arm.json"} {
			manifestPath := filepath.Join(rootDir, armName, cand)
			if _, statErr := os.Stat(manifestPath); statErr == nil {
				cfg.Arms[armName] = config.ArmWorkloadConfig{
					Driver:       "generic",
					ManifestPath: manifestPath,
					Replicas:     1,
				}
				break
			}
		}
	}
}

func hasAnyTag(tags []string, targets ...string) bool {
	for _, t := range tags {
		for _, target := range targets {
			if strings.EqualFold(t, target) {
				return true
			}
		}
	}
	return false
}

func subscribeAndRegister(ctx context.Context, busObj, regObj any, manifest *protocol.ArmManifest, handler bus.MessageHandler) error {
	// Subscribe to bus
	if b, ok := busObj.(interface{ Subscribe(string, bus.MessageHandler) }); ok {
		for _, capTag := range manifest.CapabilityTags {
			b.Subscribe(capTag, handler)
		}
	} else if b, ok := busObj.(interface{ Subscribe(string, bus.MessageHandler) error }); ok {
		for _, capTag := range manifest.CapabilityTags {
			if err := b.Subscribe(capTag, handler); err != nil {
				return err
			}
		}
	}

	// Register with ring
	if r, ok := regObj.(interface{ RegisterArm(*protocol.ArmManifest) error }); ok {
		if err := r.RegisterArm(manifest); err != nil {
			return err
		}
	} else if r, ok := regObj.(interface{ RegisterArm(context.Context, *protocol.ArmManifest) error }); ok {
		if err := r.RegisterArm(ctx, manifest); err != nil {
			return err
		}
	}
	return nil
}

// documentDistillerWorker mounts the resident Document Intelligence & Action Item Extractor arm.
func documentDistillerWorker(ctx context.Context, id string, sub substrate.DataSubstrateSPI, ttl time.Duration, costs *telemetry.FinOpsCollector) (*protocol.ArmManifest, bus.MessageHandler, error) {
	cfg := docdistiller.Config{
		ArmID:  id,
		Engine: "auto",
		TTL:    ttl,
	}
	return docdistiller.NewDocumentDistillerArm(ctx, distillerCfg(cfg), sub, costs)
}

func distillerCfg(c docdistiller.Config) docdistiller.Config {
	return c
}

// distillDocument routes document analysis based on source type.
func distillDocument(source, docType, content string) DocumentAnalysisReport {
	return docdistiller.DistillDocumentDeterministic(source, docType, content)
}

// telemetryWorker is retained as a backward-compatible alias to logProcessorWorker.
func telemetryWorker(ctx context.Context, id string, sub substrate.DataSubstrateSPI, ttl time.Duration, costs *telemetry.FinOpsCollector) (*protocol.ArmManifest, bus.MessageHandler, error) {
	return logProcessorWorker(ctx, id, sub, ttl, costs)
}

// logProcessorWorker mounts the optional log stream processing worker.
func logProcessorWorker(ctx context.Context, id string, sub substrate.DataSubstrateSPI, ttl time.Duration, costs *telemetry.FinOpsCollector) (*protocol.ArmManifest, bus.MessageHandler, error) {
	manifest := &protocol.ArmManifest{
		ArmID:          id,
		RuntimeAdapter: "go-native-fsm",
		RoleName:       "Log Processing Worker",
		CapabilityTags: []string{"process-logs", "distill-telemetry"},
		Endpoint:       "local://" + id,
		EscalationGates: protocol.DefaultEscalationGates(),
	}
	manifest.Telemetry.Status = "HEALTHY"
	manifest.TouchHeartbeat()

	arm := adapter.NewNativeFSMAdapter(sub)
	if err := arm.Init(ctx, manifest); err != nil {
		return nil, nil, err
	}
	arbiter := brain.NewOctoBrain(nil)

	handler := func(ctx context.Context, env *protocol.NervousEnvelope, storage substrate.DataSubstrateSPI) (*protocol.StepResult, error) {
		started := time.Now()
		raw, _ := env.Parameters["log"].(string)
		if raw == "" {
			raw, _ = env.Parameters["logs"].(string)
		}
		if raw == "" {
			raw, _ = env.Parameters["prompt"].(string)
		}
		passed, reason := gates.PreFlightCheck(manifest, env, 1, 0)
		if strings.TrimSpace(raw) == "" && passed {
			passed = false
			reason = "expected a non-empty log payload"
		}
		if !passed {
			decision, err := arbiter.Arbitrate(ctx, gates.BuildEscalation(env, protocol.Gate1PreFlightPolicy, reason, 1, nil))
			if err != nil {
				return nil, err
			}
			costs.RecordTask(telemetry.TaskRecord{TraceID: env.TraceID, ArmID: id, Level: "BRAIN", Escalated: true, Duration: time.Since(started)})
			return &protocol.StepResult{Status: "ESCALATED", OutputMessage: reason, Metadata: map[string]any{"arbitration": decision, "trace_id": env.TraceID, "worker_id": id}}, nil
		}
		seen := make(map[string]bool)
		var unique []string
		for _, line := range strings.Split(raw, "\n") {
			line = strings.TrimSpace(line)
			if line != "" && !seen[line] {
				unique = append(unique, line)
				seen[line] = true
			}
		}
		data := []byte(strings.Join(unique, "\n"))
		uri := "sub://" + url.PathEscape(env.SessionID) + "/processed-logs/" + url.PathEscape(env.EnvelopeID)
		version, err := storage.PutArtifact(ctx, uri, 0, data, ttl)
		if errors.Is(err, substrate.ErrCASConflict) {
			existing, v, readErr := storage.GetArtifact(ctx, uri)
			if readErr != nil {
				return nil, readErr
			}
			if !bytes.Equal(existing, data) {
				return nil, fmt.Errorf("%w: envelope ID already used for a different result", substrate.ErrCASConflict)
			}
			version = v
		} else if err != nil {
			return nil, err
		} else {
			costs.RecordTask(telemetry.TaskRecord{TraceID: env.TraceID, ArmID: id, Level: "L0_DETERMINISTIC", Duration: time.Since(started)})
		}
		return &protocol.StepResult{
			Status:        "SUCCESS",
			OutputMessage: fmt.Sprintf("Log processing completed: %d unique entries deduplicated.\n%s", len(unique), string(data)),
			SubstrateRefs: []protocol.SubstrateRef{{URI: uri, Version: version, ContentType: "text/plain", ByteSize: int64(len(data))}},
			Metadata:      map[string]any{"trace_id": env.TraceID, "worker_id": id, "unique_lines": len(unique)},
		}, nil
	}

	for _, cap := range manifest.CapabilityTags {
		arm.RegisterHandler(cap, handler)
	}

	return manifest, arm.ExecuteStep, nil
}
