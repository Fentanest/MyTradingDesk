package handlers

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/fentanest/mytradingdesk/pkg/svckit/fsutil"
	"github.com/gofiber/fiber/v2"
	"gopkg.in/yaml.v3"
)

// RegisterFiles wires /api/files/* endpoints (.kis.yaml import/export/templates).
func RegisterFiles(g fiber.Router, d *Deps) {
	dir := strategiesDir(d)

	g.Post("/import", importStrategyHandler(d, dir))
	g.Post("/validate", validateStrategyFileHandler(d))

	// Export by strategy id
	g.Get("/export/:id", exportStrategyByIDHandler(d))
	g.Post("/export/:id", exportStrategyByIDHandler(d))
	g.Post("/export", exportStrategyContentHandler(d))

	// Templates listing
	g.Get("/templates", func(c *fiber.Ctx) error {
		out := make([]fiber.Map, 0)
		seen := map[string]struct{}{}
		for _, templatesDir := range strategyTemplatesDirs(d) {
			entries, err := os.ReadDir(templatesDir)
			if err != nil {
				if os.IsNotExist(err) {
					continue
				}
				return errJSON(c, fiber.StatusInternalServerError, err.Error())
			}
			for _, e := range entries {
				if e.IsDir() || !strings.HasSuffix(e.Name(), ".kis.yaml") {
					continue
				}
				id := strings.TrimSuffix(e.Name(), ".kis.yaml")
				if _, ok := seen[id]; ok {
					continue
				}
				seen[id] = struct{}{}
				path := filepath.Join(templatesDir, e.Name())
				parsed, err := parseStrategyFile(path)
				if err != nil {
					continue
				}
				out = append(out, fiber.Map{
					"id":                      id,
					"name":                    parsed.Name,
					"description":             parsed.Description,
					"category":                parsed.Category,
					"tags":                    parsed.Tags,
					"strategy_version":        parsed.StrategyVersion,
					"builder_mode":            parsed.BuilderMode,
					"param_group_count":       parsed.ParamGroupCount,
					"state_variable_count":    parsed.StateVariableCount,
					"graph_summary":           parsed.GraphSummary,
					"recommended_timeframe":   parsed.RecommendedTimeframe,
					"watchbot_defaults":       parsed.WatchBotDefaults,
					"risk_defaults":           parsed.RiskDefaults,
					"execution_cost_defaults": parsed.ExecutionCostDefaults,
					"file":                    e.Name(),
				})
			}
		}
		sort.Slice(out, func(i, j int) bool {
			return asString(out[i]["id"]) < asString(out[j]["id"])
		})
		return c.JSON(fiber.Map{
			"success":   true,
			"data":      out,
			"total":     len(out),
			"templates": out,
		})
	})

	g.Get("/templates/:id", func(c *fiber.Ctx) error {
		path, err := templatePath(d, c.Params("id"))
		if err != nil {
			return errJSON(c, fiber.StatusNotFound, "template not found")
		}
		f, err := os.Open(path)
		if err != nil {
			return errJSON(c, fiber.StatusInternalServerError, err.Error())
		}
		defer f.Close()
		raw, _ := io.ReadAll(f)
		parsed, err := parseStrategyFile(path)
		if err != nil {
			return errJSON(c, fiber.StatusInternalServerError, err.Error())
		}
		return c.JSON(fiber.Map{
			"success": true,
			"data": fiber.Map{
				"id":                      c.Params("id"),
				"name":                    parsed.Name,
				"yaml":                    string(raw),
				"strategy_version":        parsed.StrategyVersion,
				"builder_mode":            parsed.BuilderMode,
				"param_group_count":       parsed.ParamGroupCount,
				"state_variable_count":    parsed.StateVariableCount,
				"graph_summary":           parsed.GraphSummary,
				"recommended_timeframe":   parsed.RecommendedTimeframe,
				"watchbot_defaults":       parsed.WatchBotDefaults,
				"risk_defaults":           parsed.RiskDefaults,
				"execution_cost_defaults": parsed.ExecutionCostDefaults,
			},
		})
	})

	g.Get("/templates/:id/download", func(c *fiber.Ctx) error {
		id := c.Params("id")
		path, err := templatePath(d, id)
		if err != nil {
			return errJSON(c, fiber.StatusNotFound, "template not found")
		}
		return c.Download(path, id+".kis.yaml")
	})
}

func templatePath(d *Deps, id string) (string, error) {
	if strings.ContainsAny(id, "/\\") {
		return "", fiber.NewError(fiber.StatusBadRequest, "invalid id")
	}
	for _, dir := range strategyTemplatesDirs(d) {
		path := filepath.Join(dir, id+".kis.yaml")
		if _, err := os.Stat(path); err == nil {
			return path, nil
		}
	}
	return "", fiber.NewError(fiber.StatusNotFound, "template not found")
}

type rustValidationResponse struct {
	Status string `json:"status"`
	Report struct {
		Valid    bool     `json:"valid"`
		Errors   []string `json:"errors"`
		Warnings []string `json:"warnings"`
		Summary  struct {
			Name string `json:"name"`
		} `json:"summary"`
	} `json:"report"`
	Message string `json:"message"`
}

func importStrategyHandler(d *Deps, dir string) fiber.Handler {
	return func(c *fiber.Ctx) error {
		filename, content, err := readUploadedStrategyFile(c)
		if err != nil {
			return errJSON(c, fiber.StatusBadRequest, err.Error())
		}
		validation, err := validateYAMLWithRust(d, content)
		if err != nil {
			return errJSON(c, fiber.StatusBadGateway, err.Error())
		}
		if validation.Status != "success" || !validation.Report.Valid {
			errors := append([]string{}, validation.Report.Errors...)
			if validation.Status != "success" && validation.Message != "" && len(errors) == 0 {
				errors = append(errors, validation.Message)
			}
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
				"success": false,
				"data": fiber.Map{
					"valid":    false,
					"errors":   errors,
					"warnings": append([]string{}, validation.Report.Warnings...),
				},
				"message": strings.Join(errors, ", "),
			})
		}
		if err := validateImportFilename(filename); err != nil {
			return errJSON(c, fiber.StatusBadRequest, err.Error())
		}
		parsed, err := parseStrategyBytes([]byte(content), filename)
		if err != nil {
			return errJSON(c, fiber.StatusBadRequest, "invalid strategy file: "+err.Error())
		}
		storageID := normalizeImportStorageID(parsed.StorageID)
		if !importStorageIDPattern.MatchString(storageID) {
			return errJSON(c, fiber.StatusBadRequest, "invalid strategy id: only letters, digits, '_' and '-' are allowed")
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return errJSON(c, fiber.StatusInternalServerError, err.Error())
		}
		baseDir, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return errJSON(c, fiber.StatusInternalServerError, err.Error())
		}
		if baseDir, err = filepath.Abs(baseDir); err != nil {
			return errJSON(c, fiber.StatusInternalServerError, err.Error())
		}

		onConflict := strings.ToLower(strings.TrimSpace(c.FormValue("on_conflict", c.Query("on_conflict"))))
		if onConflict == "" && strings.EqualFold(strings.TrimSpace(c.FormValue("overwrite", c.Query("overwrite"))), "true") {
			onConflict = "overwrite"
		}
		switch onConflict {
		case "", "reject", "new_version", "overwrite":
		default:
			return errJSON(c, fiber.StatusBadRequest, "invalid on_conflict: use reject, new_version or overwrite")
		}

		content = string(parsed.YAML)
		exists, err := importStrategyExists(baseDir, storageID)
		if err != nil {
			return errJSON(c, fiber.StatusBadRequest, err.Error())
		}
		if exists {
			switch onConflict {
			case "new_version":
				newID, nerr := nextImportVersionID(baseDir, storageID)
				if nerr != nil {
					return errJSON(c, fiber.StatusInternalServerError, nerr.Error())
				}
				if strings.TrimSpace(parsed.Doc.Strategy.ID) != "" {
					content, err = rewriteImportStrategyID(content, newID)
					if err != nil {
						return errJSON(c, fiber.StatusBadRequest, "invalid strategy file: "+err.Error())
					}
				}
				storageID = newID
				if parsed, err = parseStrategyBytes([]byte(content), storageID+".kis.yaml"); err != nil {
					return errJSON(c, fiber.StatusBadRequest, "invalid strategy file: "+err.Error())
				}
				parsed.StorageID = storageID
				parsed.ResponseID = strategyResponseID(storageID)
			case "overwrite":
				if status, msg := checkStrategyNotRunning(c, d, storageID); status != 0 {
					return errJSON(c, status, msg)
				}
			default:
				return errJSON(c, fiber.StatusConflict, "같은 ID의 전략이 이미 있습니다. on_conflict=new_version 으로 새 버전 저장 또는 on_conflict=overwrite 로 덮어쓰기를 선택하세요: "+storageID)
			}
		}

		targetPath := filepath.Join(baseDir, storageID+".kis.yaml")
		if filepath.Dir(targetPath) != baseDir {
			return errJSON(c, fiber.StatusBadRequest, "invalid strategy path")
		}
		if fi, lerr := os.Lstat(targetPath); lerr == nil && fi.Mode()&os.ModeSymlink != 0 {
			return errJSON(c, fiber.StatusBadRequest, "strategy path is a symlink")
		}
		tmpFile, err := os.CreateTemp(baseDir, "import-*.kis.yaml")
		if err != nil {
			return errJSON(c, fiber.StatusInternalServerError, err.Error())
		}
		tmpPath := tmpFile.Name()
		_, werr := tmpFile.WriteString(content)
		serr := tmpFile.Sync()
		cerr := tmpFile.Close()
		if werr != nil || serr != nil || cerr != nil {
			_ = os.Remove(tmpPath)
			return errJSON(c, fiber.StatusInternalServerError, "write failed")
		}
		if exists && onConflict == "overwrite" {
			err = os.Rename(tmpPath, targetPath)
			if err == nil {
				if syncErr := fsutil.SyncDir(baseDir); syncErr != nil {
					err = syncErr
				}
			}
		} else {
			// no-clobber: fails if the target appeared since the check.
			err = os.Link(tmpPath, targetPath)
			_ = os.Remove(tmpPath)
			if os.IsExist(err) {
				return errJSON(c, fiber.StatusConflict, "같은 ID의 전략이 이미 있습니다: "+storageID)
			}
		}
		if err != nil {
			_ = os.Remove(tmpPath)
			return errJSON(c, fiber.StatusInternalServerError, err.Error())
		}
		parsed.Path = filepath.Base(targetPath)

		return c.JSON(fiber.Map{
			"success": true,
			"data": fiber.Map{
				"id":          parsed.ResponseID,
				"storage_id":  parsed.StorageID,
				"name":        parsed.Name,
				"category":    parsed.Category,
				"description": parsed.Description,
				"yaml":        parsed.YAML,
				"definition":  parsed.Raw,
				"warnings":    append([]string{}, validation.Report.Warnings...),
			},
			"message": "전략 가져오기 성공",
		})
	}
}

func validateStrategyFileHandler(d *Deps) fiber.Handler {
	return func(c *fiber.Ctx) error {
		_, content, err := readUploadedStrategyFile(c)
		if err != nil {
			return errJSON(c, fiber.StatusBadRequest, err.Error())
		}
		validation, err := validateYAMLWithRust(d, content)
		if err != nil {
			return errJSON(c, fiber.StatusBadGateway, err.Error())
		}
		id := "unknown"
		name := validation.Report.Summary.Name
		if parsed, parseErr := parseStrategyYAMLString(content); parseErr == nil {
			id = parsed.ResponseID
			if name == "" {
				name = parsed.Name
			}
		}
		if name == "" {
			name = id
		}
		errors := append([]string{}, validation.Report.Errors...)
		if validation.Status != "success" && validation.Message != "" && len(errors) == 0 {
			errors = append(errors, validation.Message)
		}
		return c.JSON(fiber.Map{
			"success": validation.Status == "success" && validation.Report.Valid,
			"data": fiber.Map{
				"id":       id,
				"name":     name,
				"valid":    validation.Status == "success" && validation.Report.Valid,
				"errors":   errors,
				"warnings": validation.Report.Warnings,
			},
		})
	}
}

func exportStrategyByIDHandler(d *Deps) fiber.Handler {
	return func(c *fiber.Ctx) error {
		id := c.Params("id")
		format := c.Query("format", "yaml")
		path, err := strategyPath(d, id)
		if err != nil {
			return errJSON(c, fiber.StatusNotFound, err.Error())
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return errJSON(c, fiber.StatusInternalServerError, err.Error())
		}
		return sendExportedStrategy(c, d, id, raw, format)
	}
}

func exportStrategyContentHandler(d *Deps) fiber.Handler {
	return func(c *fiber.Ctx) error {
		var body struct {
			YAMLContent string `json:"yaml_content"`
			Filename    string `json:"filename"`
			Format      string `json:"format"`
		}
		if err := c.BodyParser(&body); err != nil {
			return errJSON(c, fiber.StatusBadRequest, "invalid export payload")
		}
		if strings.TrimSpace(body.YAMLContent) == "" {
			return errJSON(c, fiber.StatusBadRequest, "yaml_content required")
		}
		filename := strings.TrimSpace(body.Filename)
		if filename == "" {
			filename = "strategy"
		}
		format := strings.TrimSpace(body.Format)
		if format == "" {
			format = "yaml"
		}
		return sendExportedStrategy(c, d, filename, []byte(body.YAMLContent), format)
	}
}

func sendExportedStrategy(c *fiber.Ctx, d *Deps, id string, raw []byte, format string) error {
	switch format {
	case "yaml":
		c.Set(fiber.HeaderContentType, "application/x-yaml")
		return c.Send(raw)
	default:
		return errJSON(c, fiber.StatusBadRequest, "unsupported export format; use yaml")
	}
}

func readUploadedStrategyFile(c *fiber.Ctx) (string, string, error) {
	file, err := c.FormFile("file")
	if err != nil {
		return "", "", fmt.Errorf("file required: %w", err)
	}
	if !strings.HasSuffix(file.Filename, ".yaml") && !strings.HasSuffix(file.Filename, ".yml") {
		return "", "", fmt.Errorf("only .yaml/.yml files allowed")
	}
	src, err := file.Open()
	if err != nil {
		return "", "", err
	}
	defer src.Close()
	body, err := io.ReadAll(src)
	if err != nil {
		return "", "", err
	}
	return file.Filename, string(body), nil
}

func parseStrategyYAMLString(content string) (parsedStrategyFile, error) {
	// Parse in-memory. Previously the content was round-tripped through a
	// "strategy-*.kis.yaml" temp file solely to reuse parseStrategyFile; the
	// random temp basename only mattered as the StorageID/Name fallback when
	// strategy.id was absent. A fixed synthetic name keeps that fallback
	// deterministic ("strategy") instead of a random temp suffix.
	return parseStrategyBytes([]byte(content), "strategy.kis.yaml")
}

// rustValidateHTTPClient bounds the import-validation upstream call; the
// default client waits forever and would pin the workspace request.
var rustValidateHTTPClient = &http.Client{Timeout: 10 * time.Second}

func validateYAMLWithRust(d *Deps, yamlContent string) (rustValidationResponse, error) {
	return postRustValidate(d, fiber.Map{"yaml": yamlContent})
}

// validateBuilderStateWithRust validates the exact builder state that would be stored.
func validateBuilderStateWithRust(d *Deps, state json.RawMessage) (rustValidationResponse, error) {
	return postRustValidate(d, fiber.Map{"builder_state": state})
}

func postRustValidate(d *Deps, body fiber.Map) (rustValidationResponse, error) {
	if d.RustEngine == "" {
		return rustValidationResponse{}, fmt.Errorf("upstream not configured")
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return rustValidationResponse{}, err
	}
	req, err := http.NewRequest(
		http.MethodPost,
		strings.TrimRight(d.RustEngine, "/")+"/api/strategy/validate",
		bytes.NewReader(payload),
	)
	if err != nil {
		return rustValidationResponse{}, err
	}
	req.Header.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)

	resp, err := rustValidateHTTPClient.Do(req)
	if err != nil {
		return rustValidationResponse{}, err
	}
	defer resp.Body.Close()

	const maxValidateResponse = 4 << 20
	body2, err := io.ReadAll(io.LimitReader(resp.Body, maxValidateResponse+1))
	if err != nil {
		return rustValidationResponse{}, err
	}
	if len(body2) > maxValidateResponse {
		return rustValidationResponse{}, fmt.Errorf("validate response exceeds %d bytes", maxValidateResponse)
	}
	var decoded rustValidationResponse
	if err := json.Unmarshal(body2, &decoded); err != nil {
		return rustValidationResponse{}, fmt.Errorf("validate decode failed: %w", err)
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		if decoded.Message != "" {
			return rustValidationResponse{}, fmt.Errorf("%s", decoded.Message)
		}
		return rustValidationResponse{}, fmt.Errorf("validate returned %s", resp.Status)
	}
	return decoded, nil
}

var (
	importStorageIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)
	importFilenamePattern  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
)

// normalizeImportStorageID maps the "custom:" alias to its stored "custom_" form.
func normalizeImportStorageID(id string) string {
	id = strings.TrimSpace(id)
	if strings.HasPrefix(id, "custom:") {
		return "custom_" + strings.TrimPrefix(id, "custom:")
	}
	return id
}

func validateImportFilename(filename string) error {
	if filename == "" || strings.ContainsAny(filename, "/\\\x00") || strings.Contains(filename, "..") || filepath.Base(filename) != filename {
		return fmt.Errorf("invalid filename")
	}
	stem := strings.TrimSuffix(strings.TrimSuffix(filename, ".yaml"), ".yml")
	if !importFilenamePattern.MatchString(stem) {
		return fmt.Errorf("invalid filename: only letters, digits, '.', '_' and '-' are allowed")
	}
	return nil
}

// importStrategyExists reports whether any alias of storageID is already stored.
// A symlink at a candidate path is rejected rather than followed.
func importStrategyExists(baseDir, storageID string) (bool, error) {
	found := false
	for _, id := range strategyStorageIDs(storageID) {
		for _, ext := range []string{".kis.yaml", ".yaml"} {
			fi, err := os.Lstat(filepath.Join(baseDir, id+ext))
			if err != nil {
				continue
			}
			if fi.Mode()&os.ModeSymlink != 0 {
				return false, fmt.Errorf("strategy path is a symlink")
			}
			found = true
		}
	}
	return found, nil
}

func nextImportVersionID(baseDir, storageID string) (string, error) {
	for v := 2; v < 10000; v++ {
		candidate := fmt.Sprintf("%s_v%d", storageID, v)
		if !importStorageIDPattern.MatchString(candidate) {
			break
		}
		exists, err := importStrategyExists(baseDir, candidate)
		if err != nil {
			return "", err
		}
		if !exists {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("no free version id for %s", storageID)
}

func rewriteImportStrategyID(content, newID string) (string, error) {
	var root yaml.Node
	if err := yaml.Unmarshal([]byte(content), &root); err != nil {
		return "", err
	}
	if len(root.Content) == 0 || root.Content[0].Kind != yaml.MappingNode {
		return "", fmt.Errorf("not a mapping")
	}
	doc := root.Content[0]
	for i := 0; i+1 < len(doc.Content); i += 2 {
		if doc.Content[i].Value != "strategy" || doc.Content[i+1].Kind != yaml.MappingNode {
			continue
		}
		st := doc.Content[i+1]
		for j := 0; j+1 < len(st.Content); j += 2 {
			if st.Content[j].Value == "id" {
				st.Content[j+1].Value = newID
				st.Content[j+1].Tag = "!!str"
				st.Content[j+1].Style = 0
				out, err := yaml.Marshal(&root)
				return string(out), err
			}
		}
	}
	return "", fmt.Errorf("strategy.id not found")
}

type runningJobsResponse struct {
	Status string `json:"status"`
	Data   struct {
		Jobs []struct {
			StrategyID string `json:"strategy_id"`
			Enabled    bool   `json:"enabled"`
			Status     string `json:"status"`
		} `json:"jobs"`
	} `json:"data"`
}

// checkStrategyNotRunning fails closed: any lookup failure or a running
// watch-bot job using the strategy blocks the overwrite. Returns (0,"") when allowed.
func checkStrategyNotRunning(c *fiber.Ctx, d *Deps, storageID string) (int, string) {
	if d.RustEngine == "" {
		return fiber.StatusBadGateway, "워치봇 실행 여부를 확인할 수 없어 덮어쓰기를 차단했습니다"
	}
	ids := map[string]struct{}{}
	for _, id := range strategyStorageIDs(storageID) {
		ids[id] = struct{}{}
	}
	client := httpClientFactory(10 * time.Second)
	for _, m := range []string{"prod", "vps"} {
		for _, kind := range []string{"live-order", "dry-run"} {
			q := url.Values{}
			q.Set("user_id", user(c))
			q.Set("mode", m)
			q.Set("workspace_kind", kind)
			req, err := http.NewRequestWithContext(c.Context(), http.MethodGet, strings.TrimRight(d.RustEngine, "/")+"/api/auto-trading/jobs?"+q.Encode(), nil)
			if err != nil {
				return fiber.StatusBadGateway, "워치봇 작업 조회 실패로 덮어쓰기를 차단했습니다"
			}
			resp, err := client.Do(req)
			if err != nil {
				return fiber.StatusBadGateway, "워치봇 작업 조회 실패로 덮어쓰기를 차단했습니다"
			}
			body, rerr := io.ReadAll(resp.Body)
			resp.Body.Close()
			var parsed runningJobsResponse
			if rerr != nil || resp.StatusCode != http.StatusOK || json.Unmarshal(body, &parsed) != nil || parsed.Status != "success" {
				return fiber.StatusBadGateway, "워치봇 작업 조회 실패로 덮어쓰기를 차단했습니다"
			}
			for _, job := range parsed.Data.Jobs {
				if _, ok := ids[strings.TrimSpace(job.StrategyID)]; ok && (job.Enabled || strings.EqualFold(job.Status, "running")) {
					return fiber.StatusConflict, "실행 중인 워치봇 작업이 이 전략을 사용 중이라 덮어쓸 수 없습니다"
				}
			}
		}
	}
	return 0, ""
}
