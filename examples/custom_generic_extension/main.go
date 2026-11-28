package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"octpex/internal/cli"
	"octpex/pkg/system_arms/generic"
	"octpex/pkg/bus"
	"octpex/pkg/config"
	"octpex/pkg/protocol"
	"octpex/pkg/ring"
	"octpex/pkg/substrate"
	"octpex/pkg/telemetry"
	"octpex/pkg/tool"
	"time"
)

// Demonstrates extending Generic Arm (NewGenericArm) when YAML config alone is not enough:
// - Reuses arm.yaml, SKILL.md, DynamicMCPBox, SLM ReAct loop, and CAS substrate
// - Injects a custom deterministic Go tool (calc_sla_headroom)
// - Injects a custom Gate 2 VerifierFunc enforcing strict JSON fields
func NewExtendedSLAArm(ctx context.Context, instanceID string, workload config.ArmWorkloadConfig, sub substrate.DataSubstrateSPI, ttl time.Duration, costs *telemetry.FinOpsCollector, slm *config.SLMProfileConfig) (*protocol.ArmManifest, bus.MessageHandler, error) {
	slaTool := generic.ExtraToolBinding{
		Schema: &tool.ToolSchema{
			Name:        "calc_sla_headroom",
			Description: "Deterministically computes SLA headroom in ms (target_ms - p99_ms).",
			Parameters: map[string]any{
				"p99_ms":    "observed P99 latency in milliseconds",
				"target_ms": "target SLA threshold in milliseconds",
			},
		},
		Handler: func(ctx context.Context, params map[string]any) (*tool.ToolResult, error) {
			p99, _ := params["p99_ms"].(float64)
			target, _ := params["target_ms"].(float64)
			headroom := target - p99
			status := "PASS"
			if headroom < 0 {
				status = "BREACH"
			}
			out, _ := json.Marshal(map[string]any{"status": status, "headroom_ms": headroom})
			return &tool.ToolResult{ToolName: "calc_sla_headroom", Success: true, Output: string(out)}, nil
		},
	}

	slaVerifier := func(ctx context.Context, output []byte) error {
		var parsed map[string]any
		if err := json.Unmarshal(output, &parsed); err != nil {
			return fmt.Errorf("output must be valid JSON: %w", err)
		}
		status, _ := parsed["status"].(string)
		if status != "PASS" && status != "BREACH" {
			return errors.New("status must be PASS or BREACH")
		}
		if _, ok := parsed["headroom_ms"]; !ok {
			return errors.New("missing required field headroom_ms")
		}
		return nil
	}

	return generic.NewGenericArm(ctx, generic.GenericArmConfig{
		ArmID:        instanceID,
		ManifestPath: workload.ManifestPath,
		WorkloadCfg:  workload,
		SLMProfile:   slm,
		TTL:          ttl,
		ExtraTools:   []generic.ExtraToolBinding{slaTool},
		Verifier:     slaVerifier,
	}, sub, costs)
}

func main() {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Register the extended generic driver under a custom driver name
	cli.RegisterArmDriver("custom_sla_auditor", NewExtendedSLAArm)

	cfg := &config.Config{
		Profile:     "local",
		Ring:        config.RingConfig{HeartbeatTTL: 5 * time.Second},
		Substrate:   config.SubstrateConfig{DefaultTTL: time.Hour},
		ArmsManager: config.ArmsManagerConfig{Switches: map[string]bool{"arm-sla-auditor": true}},
		Arms: map[string]config.ArmWorkloadConfig{
			"arm-sla-auditor": {
				Driver:       "custom_sla_auditor",
				ManifestPath: "examples/custom_generic_extension/arm.yaml",
				Replicas:     1,
				SLMProfile:   "none",
			},
		},
	}

	sub := substrate.NewInMemorySubstrate()
	costs := telemetry.NewFinOpsCollector(telemetry.DefaultPricingRates())
	b := bus.NewLocalNervousBus(8)
	defer b.Close()
	reg := ring.NewCapabilityRegistry(time.Minute)

	if err := cli.MountConfiguredArms(ctx, cfg, sub, b, reg, costs); err != nil {
		log.Fatalf("mount extended arm failed: %v", err)
	}

	env := protocol.NewEnvelope("env-sla-1", "tr-sla-1", "sess-sla", protocol.PlaneVertical, protocol.MsgTaskDispatch, "demo-caller")
	env.TargetCapability = "audit-sla"
	env.Parameters["msg"] = "Audit service latency p99_ms=180 target_ms=250"

	res, err := b.Publish(ctx, env)
	if err != nil {
		log.Fatalf("dispatch failed: %v", err)
	}
	fmt.Printf("Status: %s\nToolSchema: %v\nOutput:\n%s\n", res.Status, reg.ListHealthyArms()[0].ToolSchema, res.OutputMessage)
}
