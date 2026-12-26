package handlers

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v2"
)

const (
	workspaceBuilderStrategiesTRID = "WORKSPACE-BUILDER-STRATEGIES"
	workspaceExecuteStocksTRID     = "WORKSPACE-EXECUTE-STOCKS"
	workspaceCustomStrategiesMax   = 50
)

var workspaceStrategyMu sync.Mutex

type workspaceStoredStrategy struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	CreatedAt string          `json:"createdAt"`
	UpdatedAt string          `json:"updatedAt"`
	State     json.RawMessage `json:"state"`
}

type workspaceStoredStock struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

type workspaceStrategyFile struct {
	User       string                    `json:"user"`
	Mode       string                    `json:"mode"`
	UpdatedAt  string                    `json:"updated_at,omitempty"`
	Strategies []workspaceStoredStrategy `json:"strategies"`
}

type workspaceStockFile struct {
	User      string                 `json:"user"`
	Mode      string                 `json:"mode"`
	UpdatedAt string                 `json:"updated_at,omitempty"`
	Entries   []workspaceStoredStock `json:"entries"`
}

func RegisterWorkspaceState(g fiber.Router, d *Deps) {
	g.Get("/strategy-builder/custom-strategies", func(c *fiber.Ctx) error {
		file, err := loadWorkspaceStrategyFile(builderCustomStrategiesPath(d, user(c), mode(c)))
		if err != nil {
			return errJSON(c, fiber.StatusInternalServerError, err.Error())
		}
		return c.JSON(successEnvelope(workspaceBuilderStrategiesTRID, fiber.Map{
			"user":       user(c),
			"mode":       mode(c),
			"count":      len(file.Strategies),
			"updated_at": file.UpdatedAt,
			"strategies": file.Strategies,
		}))
	})

	g.Post("/strategy-builder/custom-strategies", func(c *fiber.Ctx) error {
		var body struct {
			Strategies []workspaceStoredStrategy `json:"strategies"`
		}
		if err := json.Unmarshal(c.Body(), &body); err != nil || body.Strategies == nil {
			var strategies []workspaceStoredStrategy
			if err := json.Unmarshal(c.Body(), &strategies); err != nil {
				return errJSON(c, fiber.StatusBadRequest, "invalid custom strategies payload")
			}
			body.Strategies = strategies
		}

		// Rust validation runs outside the lock (network). New records are checked
		// against a snapshot; the locked section below re-checks that nothing
		// unverified slipped in meanwhile.
		listPath := builderCustomStrategiesPath(d, user(c), mode(c))
		workspaceStrategyMu.Lock()
		snapshot, snapErr := loadWorkspaceStrategyFile(listPath)
		workspaceStrategyMu.Unlock()
		if snapErr != nil {
			return errJSON(c, 500, "전략 목록을 확인하지 못했습니다")
		}
		verified := unverifiedWorkspaceStrategies(snapshot.Strategies, normalizeWorkspaceStrategies(body.Strategies))
		for _, item := range verified {
			if blocked, err := workspaceValidationFailure(c, d, item.State); blocked {
				return err
			}
		}

		workspaceStrategyMu.Lock()
		defer workspaceStrategyMu.Unlock()

		// Legacy list writers may only append: partial/fallback lists cannot
		// remove or replace current records. Explicit changes use /import.
		current, err := loadWorkspaceStrategyFile(builderCustomStrategiesPath(d, user(c), mode(c)))
		if err != nil {
			return errJSON(c, 500, "전략 목록을 확인하지 못했습니다")
		}
		incoming := normalizeWorkspaceStrategies(body.Strategies)
		for _, item := range unverifiedWorkspaceStrategies(current.Strategies, incoming) {
			ok := false
			for _, checked := range verified {
				if sameWorkspaceStrategy(checked, item) {
					ok = true
					break
				}
			}
			if !ok {
				return errJSON(c, 409, "현재 전략 목록이 변경되었습니다. 새로고침해주세요")
			}
		}
		if len(incoming) > workspaceCustomStrategiesMax {
			return errJSON(c, 409, "전략은 50개까지 보관할 수 있습니다")
		}
		for _, prior := range current.Strategies {
			found := false
			for _, next := range incoming {
				if sameWorkspaceStrategy(prior, next) {
					found = true
					break
				}
			}
			if !found {
				return errJSON(c, 409, "현재 전략 목록이 변경되었습니다. 새로고침해주세요")
			}
		}

		file := workspaceStrategyFile{
			User:       user(c),
			Mode:       mode(c),
			UpdatedAt:  time.Now().Format(time.RFC3339),
			Strategies: normalizeWorkspaceStrategies(body.Strategies),
		}
		if err := saveWorkspaceStrategyFile(builderCustomStrategiesPath(d, file.User, file.Mode), file); err != nil {
			return errJSON(c, fiber.StatusInternalServerError, err.Error())
		}
		return c.JSON(successEnvelope(workspaceBuilderStrategiesTRID, fiber.Map{
			"user":       file.User,
			"mode":       file.Mode,
			"count":      len(file.Strategies),
			"updated_at": file.UpdatedAt,
			"strategies": file.Strategies,
		}))
	})

	g.Post("/strategy-builder/custom-strategies/import", func(c *fiber.Ctx) error {
		var body struct {
			Strategy *workspaceStoredStrategy `json:"strategy"`
			DeleteID string                   `json:"delete_id"`
			Expected *workspaceStoredStrategy `json:"expected"`
		}
		if err := json.Unmarshal(c.Body(), &body); err != nil || (body.Strategy == nil) == (body.DeleteID == "") {
			return errJSON(c, 400, "가져올 전략을 확인해주세요")
		}
		// Validate the normalized record that will actually be stored, outside the
		// lock. delete_id never needs Rust.
		if body.Strategy != nil {
			normalized := normalizeWorkspaceStrategies([]workspaceStoredStrategy{*body.Strategy})
			if len(normalized) != 1 {
				return errJSON(c, 400, "가져올 전략을 확인해주세요")
			}
			if blocked, err := workspaceValidationFailure(c, d, normalized[0].State); blocked {
				return err
			}
		}
		workspaceStrategyMu.Lock()
		defer workspaceStrategyMu.Unlock()
		path := builderCustomStrategiesPath(d, user(c), mode(c))
		file, err := loadWorkspaceStrategyFile(path)
		if err != nil {
			return errJSON(c, 500, "전략 목록을 확인하지 못했습니다")
		}
		id := body.DeleteID
		if body.Strategy != nil {
			normalized := normalizeWorkspaceStrategies([]workspaceStoredStrategy{*body.Strategy})
			if len(normalized) != 1 {
				return errJSON(c, 400, "가져올 전략을 확인해주세요")
			}
			body.Strategy = &normalized[0]
			id = body.Strategy.ID
		}
		index := -1
		for i, item := range file.Strategies {
			if item.ID == id {
				index = i
				break
			}
		}
		if body.Expected != nil {
			if index < 0 || !sameWorkspaceStrategy(file.Strategies[index], *body.Expected) {
				return errJSON(c, 409, "전략이 변경되었습니다. 새로고침 후 다시 확인해주세요")
			}
		} else if index >= 0 || body.DeleteID != "" {
			return errJSON(c, 409, "기존 전략 교체를 확인해주세요")
		}
		if body.DeleteID != "" {
			file.Strategies = append(file.Strategies[:index], file.Strategies[index+1:]...)
		} else if index >= 0 {
			file.Strategies[index] = *body.Strategy
		} else {
			if len(file.Strategies) >= workspaceCustomStrategiesMax {
				return errJSON(c, 409, "전략은 50개까지 보관할 수 있습니다. 기존 전략을 확인해주세요")
			}
			file.Strategies = append(file.Strategies, *body.Strategy)
		}
		file.User, file.Mode, file.UpdatedAt = user(c), mode(c), time.Now().UTC().Format(time.RFC3339Nano)
		if err := saveWorkspaceStrategyFile(path, file); err != nil {
			return errJSON(c, 500, "전략을 보관하지 못했습니다")
		}
		return c.JSON(successEnvelope(workspaceBuilderStrategiesTRID, fiber.Map{"user": file.User, "mode": file.Mode, "count": len(file.Strategies), "updated_at": file.UpdatedAt, "strategies": file.Strategies}))
	})

	registerWorkspaceStockRoutes(g, d, "/strategy-builder/execute-stocks", workspaceExecuteStocksTRID, "invalid execute stocks payload", builderExecuteStocksPath)
}

// registerWorkspaceStockRoutes wires one GET/POST pair for a persisted stock
// list for the strategy builder.
// apart from the route path, TR ID, invalid-payload message, and storage path.
func registerWorkspaceStockRoutes(
	g fiber.Router,
	d *Deps,
	route string,
	trID string,
	invalidPayloadMsg string,
	pathFor func(d *Deps, userID, tradeMode string) string,
) {
	g.Get(route, func(c *fiber.Ctx) error {
		file, err := loadWorkspaceStockFile(pathFor(d, user(c), mode(c)))
		if err != nil {
			return errJSON(c, fiber.StatusInternalServerError, err.Error())
		}
		return c.JSON(successEnvelope(trID, fiber.Map{
			"user":       user(c),
			"mode":       mode(c),
			"count":      len(file.Entries),
			"updated_at": file.UpdatedAt,
			"entries":    file.Entries,
		}))
	})

	g.Post(route, func(c *fiber.Ctx) error {
		var body struct {
			Entries []workspaceStoredStock `json:"entries"`
		}
		if err := json.Unmarshal(c.Body(), &body); err != nil || body.Entries == nil {
			var entries []workspaceStoredStock
			if err := json.Unmarshal(c.Body(), &entries); err != nil {
				return errJSON(c, fiber.StatusBadRequest, invalidPayloadMsg)
			}
			body.Entries = entries
		}

		file := workspaceStockFile{
			User:      user(c),
			Mode:      mode(c),
			UpdatedAt: time.Now().Format(time.RFC3339),
			Entries:   normalizeWorkspaceStocks(body.Entries),
		}
		if err := saveWorkspaceStockFile(pathFor(d, file.User, file.Mode), file); err != nil {
			return errJSON(c, fiber.StatusInternalServerError, err.Error())
		}
		return c.JSON(successEnvelope(trID, fiber.Map{
			"user":       file.User,
			"mode":       file.Mode,
			"count":      len(file.Entries),
			"updated_at": file.UpdatedAt,
			"entries":    file.Entries,
		}))
	})
}

func normalizeWorkspaceStrategies(strategies []workspaceStoredStrategy) []workspaceStoredStrategy {
	if len(strategies) == 0 {
		return []workspaceStoredStrategy{}
	}
	latestByID := make(map[string]workspaceStoredStrategy, len(strategies))
	for _, item := range strategies {
		item.ID = strings.TrimSpace(item.ID)
		item.Name = strings.TrimSpace(item.Name)
		item.CreatedAt = strings.TrimSpace(item.CreatedAt)
		item.UpdatedAt = strings.TrimSpace(item.UpdatedAt)
		if item.ID == "" || len(item.State) == 0 {
			continue
		}
		if item.Name == "" {
			item.Name = item.ID
		}
		if item.CreatedAt == "" {
			item.CreatedAt = item.UpdatedAt
		}
		if existing, ok := latestByID[item.ID]; ok && existing.UpdatedAt >= item.UpdatedAt {
			continue
		}
		latestByID[item.ID] = item
	}

	out := make([]workspaceStoredStrategy, 0, len(latestByID))
	for _, item := range latestByID {
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool {
		leftTime := out[i].UpdatedAt
		if leftTime == "" {
			leftTime = out[i].CreatedAt
		}
		rightTime := out[j].UpdatedAt
		if rightTime == "" {
			rightTime = out[j].CreatedAt
		}
		if leftTime == rightTime {
			return out[i].ID < out[j].ID
		}
		return leftTime > rightTime
	})
	return out
}

func normalizeWorkspaceStocks(entries []workspaceStoredStock) []workspaceStoredStock {
	if len(entries) == 0 {
		return []workspaceStoredStock{}
	}
	out := make([]workspaceStoredStock, 0, len(entries))
	indexByCode := make(map[string]int, len(entries))
	for _, item := range entries {
		item.Code = strings.TrimSpace(item.Code)
		item.Name = strings.TrimSpace(item.Name)
		if item.Code == "" {
			continue
		}
		key := strings.ToUpper(item.Code)
		if idx, ok := indexByCode[key]; ok {
			if out[idx].Name == "" && item.Name != "" {
				out[idx].Name = item.Name
			}
			continue
		}
		indexByCode[key] = len(out)
		out = append(out, item)
	}
	return out
}

func loadWorkspaceJSONFile[T any](path string, emptyDefault T, normalize func(*T)) (T, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return emptyDefault, nil
		}
		var zero T
		return zero, err
	}
	var file T
	if err := json.Unmarshal(raw, &file); err != nil {
		var zero T
		return zero, err
	}
	if normalize != nil {
		normalize(&file)
	}
	return file, nil
}

func ensureNonNilStrategies(file *workspaceStrategyFile) {
	if file.Strategies == nil {
		file.Strategies = []workspaceStoredStrategy{}
	}
}

func normalizeWorkspaceStockFile(file *workspaceStockFile) {
	file.Entries = normalizeWorkspaceStocks(file.Entries)
}

func loadWorkspaceStrategyFile(path string) (workspaceStrategyFile, error) {
	return loadWorkspaceJSONFile(path, workspaceStrategyFile{Strategies: []workspaceStoredStrategy{}}, ensureNonNilStrategies)
}

func loadWorkspaceStockFile(path string) (workspaceStockFile, error) {
	return loadWorkspaceJSONFile(path, workspaceStockFile{Entries: []workspaceStoredStock{}}, normalizeWorkspaceStockFile)
}

func saveWorkspaceJSONFile(path string, file any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return writeJSONAtomically(path, file)
}

func saveWorkspaceStrategyFile(path string, file workspaceStrategyFile) error {
	return saveWorkspaceJSONFile(path, file)
}

func saveWorkspaceStockFile(path string, file workspaceStockFile) error {
	return saveWorkspaceJSONFile(path, file)
}

func workspaceStatePath(d *Deps, state string, userID, tradeMode string) string {
	return filepath.Join(
		defaultDataRootValue(d.DataRoot),
		"strategy-builder",
		"state",
		state,
		sanitizeTrendPathSegment(userID),
		sanitizeTrendPathSegment(tradeMode)+".json",
	)
}

func builderCustomStrategiesPath(d *Deps, userID, tradeMode string) string {
	return workspaceStatePath(d, "custom-strategies", userID, tradeMode)
}

func builderExecuteStocksPath(d *Deps, userID, tradeMode string) string {
	return workspaceStatePath(d, "execute-stocks", userID, tradeMode)
}

func sameWorkspaceStrategy(a, b workspaceStoredStrategy) bool {
	left, _ := json.Marshal(a)
	right, _ := json.Marshal(b)
	return bytes.Equal(left, right)
}

// workspaceValidationFailure is the fail-closed answer for a state Rust rejected
// or could not check. Nothing is written to the volume in either case.
func workspaceValidationFailure(c *fiber.Ctx, d *Deps, state json.RawMessage) (bool, error) {
	validation, err := validateBuilderStateWithRust(d, state)
	if err != nil {
		return true, errJSON(c, fiber.StatusBadGateway, "전략 검증 서버에 연결하지 못해 저장하지 않았습니다: "+err.Error())
	}
	if validation.Status != "success" || !validation.Report.Valid {
		errs := append([]string{}, validation.Report.Errors...)
		if len(errs) == 0 && validation.Message != "" {
			errs = append(errs, validation.Message)
		}
		message := "전략 검증에 실패했습니다"
		if len(errs) > 0 {
			message = strings.Join(errs, ", ")
		}
		return true, c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
			"status":  "error",
			"success": false,
			"message": message,
			"data": fiber.Map{
				"valid":    false,
				"errors":   errs,
				"warnings": append([]string{}, validation.Report.Warnings...),
			},
		})
	}
	return false, nil
}

// unverifiedWorkspaceStrategies returns incoming records not already stored verbatim.
func unverifiedWorkspaceStrategies(current, incoming []workspaceStoredStrategy) []workspaceStoredStrategy {
	out := []workspaceStoredStrategy{}
	for _, next := range incoming {
		known := false
		for _, prior := range current {
			if sameWorkspaceStrategy(prior, next) {
				known = true
				break
			}
		}
		if !known {
			out = append(out, next)
		}
	}
	return out
}
