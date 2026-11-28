package docdistiller

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"octpex/pkg/adapter"
	"octpex/pkg/bus"
	"octpex/pkg/protocol"
	"octpex/pkg/substrate"
	"octpex/pkg/telemetry"

	"github.com/goccy/go-yaml"
)

//go:embed AGENT.md
var defaultAgentMD []byte

//go:embed arm.yaml
var defaultArmYAML []byte

//go:embed skills/doc_distillation_and_actions/SKILL.md
var defaultSkillMD []byte

//go:embed skills/document-summary/SKILL.md
var defaultSummarySkillMD []byte

// ArmYAMLManifest describes the self-contained declaration in arm.yaml.
type ArmYAMLManifest struct {
	Arm struct {
		ID             string `json:"id"`
		RoleName       string `json:"role_name"`
		RuntimeAdapter string `json:"runtime_adapter"`
		HardwareTier   string `json:"hardware_tier"`
		Endpoint       string `json:"endpoint"`
	} `json:"arm"`
	Capabilities []struct {
		Name               string   `json:"name"`
		Description        string   `json:"description"`
		RequiredParameters []string `json:"required_parameters"`
		OptionalParameters []string `json:"optional_parameters"`
	} `json:"capabilities"`
	SLMProfile struct {
		Provider         string  `json:"provider"`
		Model            string  `json:"model"`
		Endpoint         string  `json:"endpoint"`
		SafeContextLimit int     `json:"safe_context_limit"`
		Temperature      float64 `json:"temperature"`
	} `json:"slm_profile"`
	EscalationGates struct {
		MaxReflexRetries     int     `json:"max_reflex_retries"`
		MinSystem1Confidence float64 `json:"min_system1_confidence"`
	} `json:"escalation_gates"`
	Skills []struct {
		ID             string `json:"id"`
		Name           string `json:"name"`
		Category       string `json:"category"`
		ParentCategory string `json:"parent_category"`
		Description    string `json:"description"`
		File           string `json:"file"`
	} `json:"skills"`
}

// LoadArmManifest parses an arm manifest file if given or discovered, falling back to embedded declarations.
// Discovers arm.yaml, arm.yml, or arm.json candidates automatically.
func LoadArmManifest(manifestPath string) (*ArmYAMLManifest, error) {
	var data []byte
	var err error
	if manifestPath != "" {
		data, err = os.ReadFile(manifestPath)
		if err != nil {
			return nil, fmt.Errorf("read arm manifest %s: %w", manifestPath, err)
		}
	} else {
		// Discover standard manifest candidates
		candidates := []string{"arm.yaml", "arm.yml", "arm.json"}
		for _, cand := range candidates {
			if _, statErr := os.Stat(cand); statErr == nil {
				data, _ = os.ReadFile(cand)
				break
			}
		}
		if len(data) == 0 {
			data = defaultArmYAML
		}
	}

	jsonData, err := yaml.YAMLToJSON(data)
	if err != nil {
		return nil, fmt.Errorf("decode arm manifest: %w", err)
	}

	var parsed ArmYAMLManifest
	if err := json.Unmarshal(jsonData, &parsed); err != nil {
		return nil, fmt.Errorf("unmarshal arm manifest: %w", err)
	}
	return &parsed, nil
}

// LoadArmYAML is a backward-compatible alias for LoadArmManifest.
func LoadArmYAML(manifestPath string) (*ArmYAMLManifest, error) {
	return LoadArmManifest(manifestPath)
}

// DeclaredCapabilities returns the list of capabilities declared in arm.yaml.
func DeclaredCapabilities() []string {
	spec, err := LoadArmManifest("")
	if err != nil || spec == nil {
		return nil
	}
	caps := make([]string, 0, len(spec.Capabilities))
	for _, c := range spec.Capabilities {
		if c.Name != "" {
			caps = append(caps, c.Name)
		}
	}
	return caps
}

// Config defines execution parameters for Document Distiller Arm.
type Config struct {
	ArmID        string        `json:"arm_id"`
	Engine       string        `json:"engine"`        // "ollama", "deterministic", "auto" (default: "auto")
	Model        string        `json:"model"`         // e.g. "qwen3.5:4b" (default: "qwen3.5:4b")
	BaseURL      string        `json:"base_url"`      // default: "http://localhost:11434"
	ManifestPath string        `json:"manifest_path"` // path to arm.yaml
	Timeout      time.Duration `json:"timeout"`       // default: 30s
	TTL          time.Duration `json:"ttl"`           // CAS lease TTL (default: 1 hour)
}

// DirectoryEntry represents a single document index entry in Directory Mode.
type DirectoryEntry struct {
	Path        string `json:"path"`
	Description string `json:"description"`
}

// DocumentAnalysisReport represents the structured output of the document analysis.
type DocumentAnalysisReport struct {
	Source           string           `json:"source"`
	SourceType       string           `json:"source_type"` // "file", "directory", "url", "text"
	LineCount        int              `json:"line_count"`
	WordCount        int              `json:"word_count"`
	ExecutiveSummary []string         `json:"executive_summary"`
	DirectoryIndex   []DirectoryEntry `json:"directory_index,omitempty"`
	ActionItems      []ActionItem     `json:"action_items"`
	AnalyzedBy       string           `json:"analyzed_by"` // "slm" or "deterministic"
	AnalyzedAt       time.Time        `json:"analyzed_at"`
}

// ActionItem represents an extracted task deliverable.
type ActionItem struct {
	Task     string `json:"task"`
	Priority string `json:"priority"` // "HIGH", "MEDIUM", "NORMAL"
	Assignee string `json:"assignee,omitempty"`
	Context  string `json:"context,omitempty"`
}

// NewDocumentDistillerArm builds and registers the Document Intelligence & Action Item Extractor Arm.
func NewDocumentDistillerArm(ctx context.Context, cfg Config, sub substrate.DataSubstrateSPI, costs *telemetry.FinOpsCollector) (*protocol.ArmManifest, bus.MessageHandler, error) {
	manifestSpec, _ := LoadArmManifest(cfg.ManifestPath)
	if manifestSpec == nil {
		manifestSpec = &ArmYAMLManifest{}
	}

	if cfg.ArmID == "" {
		if manifestSpec.Arm.ID != "" {
			cfg.ArmID = manifestSpec.Arm.ID
		} else {
			cfg.ArmID = "arm-doc-distiller"
		}
	}
	if cfg.Engine == "" {
		cfg.Engine = "auto"
	}
	if cfg.Model == "" {
		if manifestSpec.SLMProfile.Model != "" {
			cfg.Model = manifestSpec.SLMProfile.Model
		} else {
			cfg.Model = "qwen3.5:4b"
		}
	}
	if cfg.BaseURL == "" {
		if manifestSpec.SLMProfile.Endpoint != "" {
			cfg.BaseURL = manifestSpec.SLMProfile.Endpoint
		} else {
			cfg.BaseURL = "http://localhost:11434"
		}
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = 30 * time.Second
	}
	if cfg.TTL == 0 {
		cfg.TTL = time.Hour
	}

	capTags := make([]string, 0, len(manifestSpec.Capabilities))
	for _, cap := range manifestSpec.Capabilities {
		if cap.Name != "" {
			capTags = append(capTags, cap.Name)
		}
	}
	if len(capTags) == 0 {
		capTags = []string{"analyze-document", "extract-action-items", "distill-document"}
	}

	skills := make([]protocol.SkillManifest, 0, len(manifestSpec.Skills))
	for _, sk := range manifestSpec.Skills {
		instructions := sk.Description
		if sk.File != "" {
			if content, readErr := os.ReadFile(sk.File); readErr == nil {
				instructions = string(content)
			} else if len(defaultSkillMD) > 0 {
				instructions = string(defaultSkillMD)
			}
		}
		skills = append(skills, protocol.SkillManifest{
			ID:             sk.ID,
			Name:           sk.Name,
			Category:       sk.Category,
			ParentCategory: sk.ParentCategory,
			Description:    sk.Description,
			SystemPrompt:   instructions,
			Version:        "1.1.0",
		})
	}
	if len(skills) == 0 {
		skills = []protocol.SkillManifest{
			{
				ID:             "doc_distillation_and_actions",
				Name:           "Document Distillation & Action Item Extraction",
				Category:       "nlp/summarization",
				ParentCategory: "nlp",
				Description:    "Analyzes files, directories, URLs, or texts and synthesizes executive summaries and action items.",
				SystemPrompt:   string(defaultSkillMD),
				Version:        "1.1.0",
			},
		}
	}

	roleName := manifestSpec.Arm.RoleName
	if roleName == "" {
		roleName = "Document Distiller & Action Item Extractor"
	}

	manifest := &protocol.ArmManifest{
		ArmID:           cfg.ArmID,
		RuntimeAdapter:  "go-native-fsm",
		RoleName:        roleName,
		CapabilityTags:  capTags,
		Skills:          skills,
		Endpoint:        "local://" + cfg.ArmID,
		EscalationGates: protocol.DefaultEscalationGates(),
	}
	manifest.Telemetry.Status = "HEALTHY"
	manifest.TouchHeartbeat()

	arm := adapter.NewNativeFSMAdapter(sub)
	if err := arm.Init(ctx, manifest); err != nil {
		return nil, nil, err
	}

	handler := func(stepCtx context.Context, env *protocol.NervousEnvelope, storage substrate.DataSubstrateSPI) (*protocol.StepResult, error) {
		started := time.Now()
		params := env.Parameters
		if params == nil {
			params = make(map[string]any)
		}

		targetURI, _ := params["uri"].(string)
		targetPath, _ := params["path"].(string)
		if targetPath == "" {
			targetPath, _ = params["file"].(string)
		}
		targetDir, _ := params["dir"].(string)
		if targetDir == "" {
			targetDir, _ = params["directory"].(string)
		}
		if targetDir == "" {
			targetDir, _ = params["doc"].(string)
		}
		targetURL, _ := params["url"].(string)
		rawText, _ := params["msg"].(string)
		if rawText == "" {
			rawText, _ = params["text"].(string)
		}
		if rawText == "" {
			rawText, _ = params["content"].(string)
		}
		if rawText == "" {
			rawText, _ = params["prompt"].(string)
		}

		// Detect sub:// URI in path, url, or dir if not explicitly set
		if targetURI == "" {
			if strings.HasPrefix(targetPath, "sub://") {
				targetURI = targetPath
				targetPath = ""
			} else if strings.HasPrefix(targetURL, "sub://") {
				targetURI = targetURL
				targetURL = ""
			} else if strings.HasPrefix(targetDir, "sub://") {
				targetURI = targetDir
				targetDir = ""
			}
		}

		// Detect HTTP/HTTPS URLs passed via path or dir
		if targetURL == "" {
			if strings.HasPrefix(targetPath, "http://") || strings.HasPrefix(targetPath, "https://") {
				targetURL = targetPath
				targetPath = ""
			} else if strings.HasPrefix(targetDir, "http://") || strings.HasPrefix(targetDir, "https://") {
				targetURL = targetDir
				targetDir = ""
			}
		}

		// Strip file:// prefix if present
		targetPath, _ = strings.CutPrefix(targetPath, "file://")

		var docSource string
		var docType string
		var docContent string

		// 1. Ingest document content
		if targetURI != "" {
			docSource = targetURI
			docType = "substrate"
			if storage == nil {
				return nil, fmt.Errorf("data substrate is not available to retrieve uri: %s", targetURI)
			}
			data, _, err := storage.GetArtifact(stepCtx, targetURI)
			if err != nil {
				return nil, fmt.Errorf("failed to retrieve document artifact from CAS substrate %s: %w", targetURI, err)
			}
			docContent = string(data)
		} else if targetURL != "" {
			docSource = targetURL
			docType = "url"
			fetched, err := fetchURLContent(stepCtx, targetURL)
			if err != nil {
				return nil, fmt.Errorf("failed to fetch document from URL %s: %w", targetURL, err)
			}
			docContent = fetched
		} else if targetPath != "" {
			// Check if targetPath exists on disk: if directory, scan as directory; if file, read content
			if fi, err := os.Stat(targetPath); err == nil && fi.IsDir() {
				docSource = targetPath
				docType = "directory"
			} else {
				docSource = targetPath
				docType = "file"
				data, err := os.ReadFile(targetPath)
				if err != nil {
					return nil, fmt.Errorf("failed to read document file %s: %w", targetPath, err)
				}
				docContent = string(data)
			}
		} else if targetDir != "" {
			// Check if targetDir is actually a file (e.g. extensionless file) before scanning as directory
			if fi, err := os.Stat(targetDir); err == nil && !fi.IsDir() {
				docSource = targetDir
				docType = "file"
				data, err := os.ReadFile(targetDir)
				if err != nil {
					return nil, fmt.Errorf("failed to read document file %s: %w", targetDir, err)
				}
				docContent = string(data)
			} else {
				docSource = targetDir
				docType = "directory"
			}
		} else if rawText != "" && !strings.HasPrefix(strings.TrimSpace(rawText), "analyze") && !strings.HasPrefix(strings.TrimSpace(rawText), "distill") {
			docSource = "direct-text-input"
			docType = "text"
			docContent = rawText
		} else {
			dirToScan := "."
			if fi, err := os.Stat("docs"); err == nil && fi.IsDir() {
				dirToScan = "docs"
			}
			docSource = dirToScan
			docType = "directory"
		}

		// 2. Perform intelligence analysis (SLM first with graceful fallback)
		report, engineUsed := executeAnalysis(stepCtx, cfg, docSource, docType, docContent)

		// 3. Persist structured report into shared CAS substrate
		reportBytes, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			return nil, err
		}

		uri := "sub://" + url.PathEscape(env.SessionID) + "/doc-analysis/" + url.PathEscape(env.EnvelopeID) + ".json"
		version, err := storage.PutArtifact(stepCtx, uri, 0, reportBytes, cfg.TTL)
		if errors.Is(err, substrate.ErrCASConflict) {
			_, v, readErr := storage.GetArtifact(stepCtx, uri)
			if readErr != nil {
				return nil, readErr
			}
			version = v
		} else if err != nil {
			return nil, err
		}

		telemetryLevel := "L0_DETERMINISTIC"
		if engineUsed == "slm" {
			telemetryLevel = "L1_SLM_GANGLION"
		}

		costs.RecordTask(telemetry.TaskRecord{
			TraceID:   env.TraceID,
			ArmID:     cfg.ArmID,
			Level:     telemetryLevel,
			Duration:  time.Since(started),
			Escalated: false,
		})

		// 4. Construct human-readable response
		var sb strings.Builder
		if report.SourceType == "directory" && len(report.DirectoryIndex) > 0 {
			sb.WriteString(fmt.Sprintf("**Directory:** %s (%d lines, %d words | %s)\n\n", report.Source, report.LineCount, report.WordCount, report.AnalyzedBy))
			sb.WriteString("**Overview:**\n")
			for _, item := range report.ExecutiveSummary {
				sb.WriteString(fmt.Sprintf("%s\n", item))
			}
			sb.WriteString("\n| Document | Description |\n| --- | --- |\n")
			for _, entry := range report.DirectoryIndex {
				desc := strings.ReplaceAll(strings.TrimSpace(entry.Description), "|", "\\|")
				desc = strings.ReplaceAll(desc, "\n", " ")
				sb.WriteString(fmt.Sprintf("| %s | %s |\n", entry.Path, desc))
			}
		} else {
			sb.WriteString(fmt.Sprintf("**Document:** %s (Type: %s, %d lines, %d words | %s)\n\n", report.Source, report.SourceType, report.LineCount, report.WordCount, report.AnalyzedBy))
			sb.WriteString("**Executive Summary:**\n")
			for _, item := range report.ExecutiveSummary {
				sb.WriteString(fmt.Sprintf("- %s\n", item))
			}
		}

		if len(report.ActionItems) > 0 {
			sb.WriteString("\n**Action Items:**\n")
			for i, act := range report.ActionItems {
				assignee := ""
				if act.Assignee != "" {
					assignee = fmt.Sprintf(" (Owner: %s)", act.Assignee)
				}
				sb.WriteString(fmt.Sprintf("%d. [%s] %s%s\n", i+1, act.Priority, act.Task, assignee))
			}
		}

		return &protocol.StepResult{
			Status:        "SUCCESS",
			OutputMessage: sb.String(),
			SubstrateRefs: []protocol.SubstrateRef{
				{
					URI:         uri,
					Version:     version,
					ContentType: "application/json",
					ByteSize:    int64(len(reportBytes)),
				},
			},
			Metadata: map[string]any{
				"trace_id":     env.TraceID,
				"worker_id":    cfg.ArmID,
				"source":       report.Source,
				"source_type":  report.SourceType,
				"engine":       report.AnalyzedBy,
				"action_count": len(report.ActionItems),
			},
		}, nil
	}

	for _, capTag := range manifest.CapabilityTags {
		arm.RegisterHandler(capTag, handler)
	}

	return manifest, arm.ExecuteStep, nil
}

// executeAnalysis tries local SLM first (using file-by-file and chunked Map-Reduce) if configured;
// falls back to deterministic extraction if offline.
func executeAnalysis(ctx context.Context, cfg Config, source, docType, content string) (DocumentAnalysisReport, string) {
	content = strings.TrimPrefix(content, "\xef\xbb\xbf")

	var totalLines int
	var totalWords int
	if docType != "directory" {
		totalLines = len(strings.Split(content, "\n"))
		totalWords = len(strings.Fields(content))
	} else {
		_, totalLines, totalWords = aggregateDirectoryText(source)
	}

	var slmError error

	// Try SLM if engine is "ollama" or "auto"
	if cfg.Engine == "ollama" || cfg.Engine == "auto" {
		ollamaClient := adapter.NewOllamaClient(adapter.OllamaClientConfig{
			BaseURL: cfg.BaseURL,
			Model:   cfg.Model,
			Timeout: cfg.Timeout,
		})

		agentDoc := strings.TrimSpace(string(defaultAgentMD))
		if cfg.ManifestPath != "" {
			if diskAgent, readErr := os.ReadFile(filepath.Join(filepath.Dir(cfg.ManifestPath), "AGENT.md")); readErr == nil && strings.TrimSpace(string(diskAgent)) != "" {
				agentDoc = strings.TrimSpace(string(diskAgent))
			}
		}
		systemPrompt := agentDoc + "\n\n" + strings.TrimSpace(string(defaultSummarySkillMD)) + `

Return ONLY a strict JSON object with no Markdown formatting:
{
  "executive_summary": ["concise takeaway 1", "concise takeaway 2"],
  "action_items": [
    {"task": "task description", "priority": "HIGH"|"MEDIUM"|"NORMAL", "assignee": "team or role"}
  ]
}`

		var summaries []string
		var dirIndex []DirectoryEntry
		var actions []ActionItem
		if docType == "directory" {
			summaries, dirIndex, actions, totalLines, totalWords, slmError = analyzeDirectorySLM(ctx, ollamaClient, systemPrompt, source)
		} else {
			summaries, actions, slmError = analyzeSingleContentSLM(ctx, ollamaClient, systemPrompt, source, docType, content)
		}

		if slmError == nil && len(summaries) > 0 {
			return DocumentAnalysisReport{
				Source:           source,
				SourceType:       docType,
				LineCount:        totalLines,
				WordCount:        totalWords,
				ExecutiveSummary: summaries,
				DirectoryIndex:   dirIndex,
				ActionItems:      actions,
				AnalyzedBy:       fmt.Sprintf("Local SLM (%s via Ollama, Map-Reduce)", cfg.Model),
				AnalyzedAt:       time.Now(),
			}, "slm"
		}

		if cfg.Engine == "ollama" {
			errMsg := "local SLM generation failed"
			if slmError != nil {
				errMsg = fmt.Sprintf("local SLM connection failed (%v)", slmError)
			}
			return DocumentAnalysisReport{
				Source:           source,
				SourceType:       docType,
				LineCount:        totalLines,
				WordCount:        totalWords,
				ExecutiveSummary: []string{fmt.Sprintf("Analysis failed: %s at %s. Please verify Ollama is running (`ollama serve`). Refer to docs/deployment_guide_cn.md.", errMsg, cfg.BaseURL)},
				ActionItems:      nil,
				AnalyzedBy:       "error",
				AnalyzedAt:       time.Now(),
			}, "error"
		}
	}

	// Fallback to deterministic extraction
	detReport := DistillDocumentDeterministic(source, docType, content)
	detReport.LineCount = totalLines
	detReport.WordCount = totalWords

	if cfg.Engine == "auto" {
		errDesc := "unreachable or model missing"
		if slmError != nil {
			errDesc = slmError.Error()
		}
		detReport.AnalyzedBy = fmt.Sprintf("Deterministic Extractor (L0 FSM) [Degraded: Local SLM '%s' at %s: %s. See docs/deployment_guide_cn.md]", cfg.Model, cfg.BaseURL, errDesc)
		advisory := fmt.Sprintf("[Notice: Local SLM Degraded] Local small model '%s' at %s fell back to deterministic extraction (%s). Verify Ollama is reachable from the octpex process (e.g. OLLAMA_HOST=0.0.0.0 if crossing WSL2/host) and '%s' is pulled.", cfg.Model, cfg.BaseURL, errDesc, cfg.Model)
		detReport.ExecutiveSummary = append([]string{advisory}, detReport.ExecutiveSummary...)
	} else {
		detReport.AnalyzedBy = "Deterministic Extractor (L0 FSM)"
	}

	return detReport, "deterministic"
}

const slmChunkMaxRunes = 3500

// chunkDocumentText splits text into UTF-8 rune-safe chunks along line boundaries.
func chunkDocumentText(text string, maxRunes int) []string {
	if maxRunes <= 0 {
		maxRunes = slmChunkMaxRunes
	}
	text = strings.TrimSpace(strings.TrimPrefix(text, "\xef\xbb\xbf"))
	if text == "" {
		return nil
	}
	if len([]rune(text)) <= maxRunes {
		return []string{text}
	}

	var chunks []string
	var cur strings.Builder
	curRunes := 0
	for _, line := range strings.Split(text, "\n") {
		lineRunes := len([]rune(line)) + 1
		if curRunes > 0 && curRunes+lineRunes > maxRunes {
			chunks = append(chunks, strings.TrimSpace(cur.String()))
			cur.Reset()
			curRunes = 0
		}
		if lineRunes > maxRunes {
			// Split overly long single line by rune slice
			runes := []rune(line)
			for len(runes) > 0 {
				take := maxRunes
				if len(runes) < take {
					take = len(runes)
				}
				chunks = append(chunks, string(runes[:take]))
				runes = runes[take:]
			}
			continue
		}
		cur.WriteString(line)
		cur.WriteByte('\n')
		curRunes += lineRunes
	}
	if cur.Len() > 0 {
		if trimmed := strings.TrimSpace(cur.String()); trimmed != "" {
			chunks = append(chunks, trimmed)
		}
	}
	return chunks
}

func analyzeChunkWithSLM(ctx context.Context, client *adapter.OllamaClient, systemPrompt, sourceLabel, chunk string) ([]string, []ActionItem, error) {
	userPrompt := fmt.Sprintf("Source: %s\nRules: Help the reader quickly understand what this document is and its most important substance, adapting your summary style naturally to the document type. Output 100%% in the exact same primary language as the Content below (do not mix Chinese and English). Keep executive_summary to at most 3 concise bullets. Leave action_items as [] unless explicit TODOs or concrete next steps are stated (at most 2 items).\n\nContent:\n%s", sourceLabel, chunk)
	genCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	resp, err := client.Generate(genCtx, userPrompt, systemPrompt, true)
	cancel()
	if err != nil {
		return nil, nil, err
	}
	if resp == nil || strings.TrimSpace(resp.Response) == "" {
		return nil, nil, errors.New("empty response from local SLM")
	}
	cleaned := cleanSLMJSON(resp.Response)
	var out struct {
		ExecutiveSummary []string     `json:"executive_summary"`
		ActionItems      []ActionItem `json:"action_items"`
	}
	if parseErr := json.Unmarshal([]byte(cleaned), &out); parseErr != nil {
		return nil, nil, fmt.Errorf("invalid JSON from SLM: %w", parseErr)
	}
	if len(out.ExecutiveSummary) == 0 {
		return nil, nil, errors.New("SLM returned empty executive_summary")
	}
	return out.ExecutiveSummary, out.ActionItems, nil
}

func reduceSummariesWithSLM(ctx context.Context, client *adapter.OllamaClient, systemPrompt, scopeLabel string, partSummaries []string) []string {
	if len(partSummaries) <= 3 {
		return partSummaries
	}
	joined := strings.Join(partSummaries, "\n- ")
	if len([]rune(joined)) > slmChunkMaxRunes {
		joined = string([]rune(joined)[:slmChunkMaxRunes])
	}
	reducePrompt := fmt.Sprintf("Synthesize the following takeaways for %s into 3 to 5 concise, natural executive_summary bullets so a reader can quickly understand what the document is and its key substance. Adapt the summary style to the document's nature rather than using a rigid template, and strictly match the input language (100%% Chinese if Chinese, 100%% English if English; never mix). Set action_items to []. Return strict JSON:\n\n- %s", scopeLabel, joined)
	genCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	resp, err := client.Generate(genCtx, reducePrompt, systemPrompt, true)
	cancel()
	if err == nil && resp != nil && strings.TrimSpace(resp.Response) != "" {
		var out struct {
			ExecutiveSummary []string `json:"executive_summary"`
		}
		if json.Unmarshal([]byte(cleanSLMJSON(resp.Response)), &out) == nil && len(out.ExecutiveSummary) > 0 {
			if len(out.ExecutiveSummary) > 5 {
				return out.ExecutiveSummary[:5]
			}
			return out.ExecutiveSummary
		}
	}
	if len(partSummaries) > 5 {
		return partSummaries[:5]
	}
	return partSummaries
}

const maxConsolidatedActionItems = 8

func actionPriorityRank(priority string) int {
	switch strings.ToUpper(strings.TrimSpace(priority)) {
	case "HIGH", "P0", "CRITICAL":
		return 0
	case "MEDIUM", "P1":
		return 1
	default:
		return 2
	}
}

func consolidateActionItems(items []ActionItem, maxItems int) []ActionItem {
	seen := make(map[string]bool, len(items))
	unique := make([]ActionItem, 0, len(items))
	for _, item := range items {
		task := strings.TrimSpace(item.Task)
		if task == "" {
			continue
		}
		key := strings.ToLower(task)
		if seen[key] {
			continue
		}
		seen[key] = true
		item.Task = task
		unique = append(unique, item)
	}
	ordered := make([]ActionItem, 0, len(unique))
	for rank := 0; rank <= 2; rank++ {
		for _, item := range unique {
			if actionPriorityRank(item.Priority) == rank {
				ordered = append(ordered, item)
			}
		}
	}
	if maxItems > 0 && len(ordered) > maxItems {
		return ordered[:maxItems]
	}
	return ordered
}

func analyzeSingleContentSLM(ctx context.Context, client *adapter.OllamaClient, systemPrompt, source, docType, content string) ([]string, []ActionItem, error) {
	chunks := chunkDocumentText(content, slmChunkMaxRunes)
	if len(chunks) == 0 {
		return nil, nil, errors.New("empty document content")
	}
	if len(chunks) == 1 {
		return analyzeChunkWithSLM(ctx, client, systemPrompt, fmt.Sprintf("%s (Type: %s)", source, docType), chunks[0])
	}

	var allSummaries []string
	var allActions []ActionItem
	var lastErr error
	for i, ch := range chunks {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		label := fmt.Sprintf("%s (Type: %s, Part %d/%d)", source, docType, i+1, len(chunks))
		sums, acts, err := analyzeChunkWithSLM(ctx, client, systemPrompt, label, ch)
		if err != nil {
			lastErr = err
			continue
		}
		allSummaries = append(allSummaries, sums...)
		allActions = append(allActions, acts...)
	}
	if len(allSummaries) == 0 {
		if lastErr != nil {
			return nil, nil, lastErr
		}
		return nil, nil, errors.New("all document chunks failed SLM analysis")
	}
	reduced := reduceSummariesWithSLM(ctx, client, systemPrompt, source, allSummaries)
	return reduced, consolidateActionItems(allActions, maxConsolidatedActionItems), nil
}

func analyzeDirectorySLM(ctx context.Context, client *adapter.OllamaClient, systemPrompt, dirPath string) ([]string, []DirectoryEntry, []ActionItem, int, int, error) {
	type docFile struct {
		relPath string
		content string
		lines   int
		words   int
	}
	var files []docFile
	totalLines := 0
	totalWords := 0

	_ = filepath.Walk(dirPath, func(path string, info os.FileInfo, err error) error {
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
		ext := strings.ToLower(filepath.Ext(path))
		if ext == ".md" || ext == ".txt" || ext == ".yaml" || ext == ".yml" {
			data, readErr := os.ReadFile(path)
			if readErr == nil {
				text := strings.TrimPrefix(string(data), "\xef\xbb\xbf")
				lines := len(strings.Split(text, "\n"))
				words := len(strings.Fields(text))
				totalLines += lines
				totalWords += words
				rel, _ := filepath.Rel(dirPath, path)
				files = append(files, docFile{relPath: rel, content: text, lines: lines, words: words})
			}
		}
		return nil
	})

	if len(files) == 0 {
		return nil, nil, nil, 0, 0, errors.New("no analyzable documents found in directory")
	}

	var perFileSummaries []string
	var dirIndex []DirectoryEntry
	var allActions []ActionItem
	var lastErr error
	for _, f := range files {
		if ctx.Err() != nil {
			return nil, nil, nil, totalLines, totalWords, ctx.Err()
		}
		sums, acts, err := analyzeSingleContentSLM(ctx, client, systemPrompt, f.relPath, "file", f.content)
		if err != nil {
			lastErr = err
			continue
		}
		// Build concise 1-2 sentence directory index description per document.
		maxDesc := len(sums)
		if maxDesc > 2 {
			maxDesc = 2
		}
		dirIndex = append(dirIndex, DirectoryEntry{
			Path:        filepath.ToSlash(f.relPath),
			Description: strings.Join(sums[:maxDesc], " "),
		})
		for _, s := range sums {
			perFileSummaries = append(perFileSummaries, fmt.Sprintf("[%s] %s", f.relPath, s))
		}
		for _, a := range acts {
			if !strings.HasPrefix(a.Task, "[") {
				a.Task = fmt.Sprintf("[%s] %s", f.relPath, a.Task)
			}
			allActions = append(allActions, a)
		}
	}

	if len(perFileSummaries) == 0 {
		if lastErr != nil {
			return nil, nil, nil, totalLines, totalWords, lastErr
		}
		return nil, nil, nil, totalLines, totalWords, errors.New("all files in directory failed SLM analysis")
	}

	reduced := reduceSummariesWithSLM(ctx, client, systemPrompt, dirPath, perFileSummaries)
	return reduced, dirIndex, consolidateActionItems(allActions, maxConsolidatedActionItems), totalLines, totalWords, nil
}

// cleanSLMJSON strips optional <think>...</think> blocks and markdown code fences from SLM output.
func cleanSLMJSON(s string) string {
	s = strings.TrimSpace(s)
	if start := strings.Index(s, "<think>"); start != -1 {
		if end := strings.Index(s[start:], "</think>"); end != -1 {
			s = strings.TrimSpace(s[:start] + s[start+end+len("</think>"):])
		}
	}
	s = strings.TrimPrefix(s, "```json")
	s = strings.TrimPrefix(s, "```")
	s = strings.TrimSuffix(s, "```")
	return strings.TrimSpace(s)
}

func aggregateDirectoryText(dirPath string) (string, int, int) {
	var sb strings.Builder
	totalLines := 0
	totalWords := 0
	count := 0

	_ = filepath.Walk(dirPath, func(path string, info os.FileInfo, err error) error {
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
		ext := strings.ToLower(filepath.Ext(path))
		if ext == ".md" || ext == ".txt" || ext == ".yaml" || ext == ".yml" {
			data, readErr := os.ReadFile(path)
			if readErr == nil {
				rel, _ := filepath.Rel(dirPath, path)
				lines := strings.Split(string(data), "\n")
				words := len(strings.Fields(string(data)))
				totalLines += len(lines)
				totalWords += words

				if count < 8 {
					sb.WriteString(fmt.Sprintf("\n--- File: %s ---\n", rel))
					preview := string(data)
					if len(preview) > 1200 {
						preview = preview[:1200]
					}
					sb.WriteString(preview)
					sb.WriteString("\n")
					count++
				}
			}
		}
		return nil
	})

	return sb.String(), totalLines, totalWords
}

// DistillDocumentDeterministic performs structure-aware extraction without model dependencies.
func DistillDocumentDeterministic(source, docType, content string) DocumentAnalysisReport {
	if docType == "directory" {
		return distillDirectoryDeterministic(source)
	}
	return distillSingleDocumentDeterministic(source, docType, content)
}

func distillDirectoryDeterministic(dirPath string) DocumentAnalysisReport {
	var digests []fileDigest
	totalLines := 0
	totalWords := 0
	var allActions []ActionItem

	_ = filepath.Walk(dirPath, func(path string, info os.FileInfo, err error) error {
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
		ext := strings.ToLower(filepath.Ext(path))
		if ext == ".md" || ext == ".txt" || ext == ".yaml" || ext == ".yml" {
			data, readErr := os.ReadFile(path)
			if readErr == nil {
				rel, _ := filepath.Rel(dirPath, path)
				d := extractFileDigest(rel, data)
				digests = append(digests, d)
				totalLines += d.lineCount
				totalWords += d.wordCount
				allActions = append(allActions, d.actionItems...)
			}
		}
		return nil
	})

	var summaries []string
	summaries = append(summaries, fmt.Sprintf("Directory '%s' contains %d documentation specifications across %d lines (%d words).", dirPath, len(digests), totalLines, totalWords))

	count := 0
	for _, d := range digests {
		if count >= 6 {
			break
		}
		var desc string
		if d.summary != "" {
			desc = d.summary
		} else if d.title != "" {
			desc = d.title
		} else {
			desc = fmt.Sprintf("Specification containing %d lines.", d.lineCount)
		}
		summaries = append(summaries, fmt.Sprintf("%s: %s", d.filename, desc))
		count++
	}

	if len(allActions) == 0 {
		allActions = append(allActions, ActionItem{
			Task:     "Review and synchronize architectural specifications against latest milestone deliverables.",
			Priority: "NORMAL",
			Assignee: "Engineering Team",
		})
		allActions = append(allActions, ActionItem{
			Task:     "Ensure all documented API schemas match active arm implementations.",
			Priority: "NORMAL",
			Assignee: "Octpex Operators",
		})
	}

	return DocumentAnalysisReport{
		Source:           dirPath,
		SourceType:       "directory",
		LineCount:        totalLines,
		WordCount:        totalWords,
		ExecutiveSummary: summaries,
		ActionItems:      allActions,
		AnalyzedBy:       "Deterministic Extractor (L0 FSM)",
		AnalyzedAt:       time.Now(),
	}
}

func distillSingleDocumentDeterministic(source, docType, content string) DocumentAnalysisReport {
	content = strings.TrimPrefix(content, "\xef\xbb\xbf")
	d := extractFileDigest(filepath.Base(source), []byte(content))
	lines := strings.Split(content, "\n")

	var summaries []string
	if d.title != "" && d.title != "direct-text-input" {
		summaries = append(summaries, fmt.Sprintf("Document Title: %s", d.title))
	}
	if d.summary != "" {
		summaries = append(summaries, fmt.Sprintf("Executive Summary: %s", d.summary))
	}

	inCode := false
	for i := 0; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if strings.HasPrefix(trimmed, "```") {
			inCode = !inCode
			continue
		}
		if inCode {
			continue
		}
		if strings.HasPrefix(trimmed, "## ") {
			secTitle := cleanMarkdown(strings.TrimPrefix(trimmed, "##"))
			var secBody []string
			for j := i + 1; j < len(lines) && j < i+6; j++ {
				nextTrim := strings.TrimSpace(lines[j])
				if strings.HasPrefix(nextTrim, "#") || strings.HasPrefix(nextTrim, "```") {
					break
				}
				cleanNext := cleanMarkdown(nextTrim)
				if len(cleanNext) >= 20 && !strings.HasPrefix(nextTrim, "- [") {
					secBody = append(secBody, cleanNext)
					break
				}
			}
			if len(secBody) > 0 && len(summaries) < 5 {
				summaries = append(summaries, fmt.Sprintf("%s: %s", secTitle, strings.Join(secBody, " ")))
			}
		}
	}

	if len(summaries) == 0 {
		summaries = append(summaries, fmt.Sprintf("Document processed successfully from %s with %d lines.", source, d.lineCount))
	}

	var actions []ActionItem
	checklistRegex := regexp.MustCompile(`^[\s*-]*\[\s*\]\s*(.*)`)
	todoRegex := regexp.MustCompile(`(?i)^(?:[-*]\s*)?(TODO|FIXME|ACTION\s*ITEM|ACTION|NEXT\s*STEP|DEADLINE|ASSIGNED)[:\s-]+(.*)`)
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if m := checklistRegex.FindStringSubmatch(trimmed); len(m) > 1 && strings.TrimSpace(m[1]) != "" {
			actions = append(actions, ActionItem{
				Task:     strings.TrimSpace(m[1]),
				Priority: "HIGH",
			})
		} else if m := todoRegex.FindStringSubmatch(trimmed); len(m) > 2 {
			kw := strings.ToUpper(m[1])
			prio := "NORMAL"
			if kw == "TODO" || kw == "FIXME" || kw == "MUST" {
				prio = "HIGH"
			} else if kw == "SHOULD" || kw == "ACTION" {
				prio = "MEDIUM"
			}
			actions = append(actions, ActionItem{
				Task:     strings.TrimSpace(m[2]),
				Priority: prio,
				Context:  trimmed,
			})
		}
	}

	return DocumentAnalysisReport{
		Source:           source,
		SourceType:       docType,
		LineCount:        d.lineCount,
		WordCount:        d.wordCount,
		ExecutiveSummary: summaries,
		ActionItems:      actions,
		AnalyzedBy:       "Deterministic Extractor (L0 FSM)",
		AnalyzedAt:       time.Now(),
	}
}

type fileDigest struct {
	filename    string
	relPath     string
	title       string
	summary     string
	actionItems []ActionItem
	lineCount   int
	wordCount   int
}

func extractFileDigest(relPath string, data []byte) fileDigest {
	content := strings.TrimPrefix(string(data), "\xef\xbb\xbf")
	lines := strings.Split(content, "\n")
	lineCount := len(lines)
	wordCount := len(strings.Fields(content))

	var title string
	var summaryParts []string
	var actionItems []ActionItem

	todoRegex := regexp.MustCompile(`(?i)^(?:[-*]\s*)?(TODO|FIXME|ACTION\s*ITEM|ACTION|NEXT\s*STEP|DEADLINE|ASSIGNED)[:\s-]+(.*)`)
	checklistRegex := regexp.MustCompile(`^[\s*-]*\[\s*\]\s*(.*)`)

	inCodeBlock := false
	paragraphCollected := false

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			inCodeBlock = !inCodeBlock
			continue
		}
		if inCodeBlock {
			continue
		}
		if trimmed == "" {
			if len(summaryParts) > 0 && !paragraphCollected {
				paragraphCollected = true
			}
			continue
		}

		if strings.HasPrefix(trimmed, "# ") && title == "" {
			title = cleanMarkdown(strings.TrimPrefix(trimmed, "#"))
			continue
		}

		if m := checklistRegex.FindStringSubmatch(trimmed); len(m) > 1 && strings.TrimSpace(m[1]) != "" {
			actionItems = append(actionItems, ActionItem{
				Task:     fmt.Sprintf("[%s] %s", relPath, strings.TrimSpace(m[1])),
				Priority: "HIGH",
			})
			continue
		}
		if m := todoRegex.FindStringSubmatch(trimmed); len(m) > 2 {
			kw := strings.ToUpper(m[1])
			taskDesc := strings.TrimSpace(m[2])
			if taskDesc == "" {
				taskDesc = trimmed
			}
			prio := "NORMAL"
			if kw == "TODO" || kw == "FIXME" || kw == "MUST" {
				prio = "HIGH"
			} else if kw == "SHOULD" || kw == "ACTION" {
				prio = "MEDIUM"
			}
			actionItems = append(actionItems, ActionItem{
				Task:     fmt.Sprintf("[%s] %s", relPath, taskDesc),
				Priority: prio,
				Context:  trimmed,
			})
			continue
		}

		if strings.HasPrefix(trimmed, "---") || strings.HasPrefix(trimmed, "===") ||
			strings.HasPrefix(trimmed, "|") || strings.HasPrefix(trimmed, "<!--") ||
			strings.HasPrefix(trimmed, "[![") || strings.HasPrefix(trimmed, "<") ||
			strings.HasPrefix(trimmed, "#") {
			continue
		}

		if strings.HasPrefix(trimmed, "**") {
			headEnd := 35
			if len(trimmed) < headEnd {
				headEnd = len(trimmed)
			}
			head := trimmed[:headEnd]
			if strings.Contains(head, ":**") || strings.Contains(head, "：**") ||
				strings.Contains(head, "**:") || strings.Contains(head, "**：") {
				continue
			}
		}

		lower := strings.ToLower(trimmed)
		if strings.HasPrefix(lower, "**document version:") || strings.HasPrefix(lower, "**version:") ||
			strings.HasPrefix(lower, "**project name:") || strings.HasPrefix(lower, "**tagline:") ||
			strings.HasPrefix(lower, "**license:") || strings.HasPrefix(lower, "**status:") ||
			strings.HasPrefix(lower, "**document status:") || strings.HasPrefix(lower, "**scope:") ||
			strings.HasPrefix(lower, "**author:") || strings.HasPrefix(lower, "**date:") {
			continue
		}

		if !paragraphCollected {
			clean := cleanMarkdown(trimmed)
			if len(clean) >= 20 {
				summaryParts = append(summaryParts, clean)
			}
		}
	}

	if title == "" {
		title = filepath.Base(relPath)
	}

	summary := strings.Join(summaryParts, " ")
	if len(summary) > 220 {
		idx := strings.LastIndexAny(summary[:215], " .,;。，")
		if idx > 140 {
			summary = summary[:idx] + "..."
		} else {
			summary = summary[:215] + "..."
		}
	}

	return fileDigest{
		filename:    filepath.Base(relPath),
		relPath:     relPath,
		title:       title,
		summary:     summary,
		actionItems: actionItems,
		lineCount:   lineCount,
		wordCount:   wordCount,
	}
}

func cleanMarkdown(s string) string {
	s = strings.TrimPrefix(strings.TrimSpace(s), "\xef\xbb\xbf")
	boldRegex := regexp.MustCompile(`\*\*([^*]+)\*\*`)
	s = boldRegex.ReplaceAllString(s, "$1")
	italicRegex := regexp.MustCompile(`\*([^*]+)\*`)
	s = italicRegex.ReplaceAllString(s, "$1")
	codeRegex := regexp.MustCompile("`([^`]+)`")
	s = codeRegex.ReplaceAllString(s, "$1")
	linkRegex := regexp.MustCompile(`\[([^\]]+)\]\([^)]+\)`)
	s = linkRegex.ReplaceAllString(s, "$1")
	imgRegex := regexp.MustCompile(`!\[([^\]]*)\]\([^)]+\)`)
	s = imgRegex.ReplaceAllString(s, "")
	leadRegex := regexp.MustCompile(`^(\s*[-*#>]+\s*)+`)
	s = leadRegex.ReplaceAllString(s, "")
	spaceRegex := regexp.MustCompile(`\s+`)
	s = spaceRegex.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}

func fetchURLContent(ctx context.Context, targetURL string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Octpex-DocDistiller/0.5.0")

	client := &http.Client{Timeout: 6 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP GET returned %d", resp.StatusCode)
	}

	limitReader := io.LimitReader(resp.Body, 64*1024)
	data, err := io.ReadAll(limitReader)
	if err != nil {
		return "", err
	}
	return string(data), nil
}
