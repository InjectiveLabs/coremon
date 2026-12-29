package main

//go:generate go run generate.go
//go:generate python3 rfq_dashboards.py --network testnet
//go:generate go run generate.go -network testnet

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/template"
	"time"
)

// networkProfile holds network specific dashboard settings.
type networkProfile struct {
	ValidatorLCDURL string
	RPCURL          string
	DatasourceUID   string
	Title           string
	UID             string
	ChainID         string

	// BondedOnly with MinShares limit the validators to the active set (testnet has lots of stale ones).
	BondedOnly bool
	MinShares  float64

	Dashboards []dashboardOutput
}

type dashboardOutput struct {
	source string
	output string
	// rfqRow is a generated RFQ row (rfq_dashboards.py) to insert after the first row, optional.
	rfqRow string
}

var networks = map[string]networkProfile{
	"mainnet": {
		ValidatorLCDURL: "https://sentry.lcd.injective.network",
		RPCURL:          "https://sentry.tm.injective.network:443",
		DatasourceUID:   "febedkgp47y0wa",
		Title:           "Coremon: Mainnet",
		UID:             "bdzlj2m9m3a4ga",
		ChainID:         "injective-1",
		Dashboards: []dashboardOutput{
			{source: "coremon_full.json.tpl", output: "coremon_full.gen.json"},
			{source: "coremon_public.json.tpl", output: "coremon_public.gen.json"},
		},
	},
	"testnet": {
		ValidatorLCDURL: "https://testnet.archival.lcd.injective.network",
		RPCURL:          "https://testnet.archival.tm.injective.network",
		DatasourceUID:   "coremon-testnet-influxdb",
		Title:           "Coremon: Testnet",
		UID:             "coremon-testnet",
		ChainID:         "injective-888",
		BondedOnly:      true,
		MinShares:       1000,
		Dashboards: []dashboardOutput{
			{
				source: "coremon_full.json.tpl",
				output: "coremon_full.testnet.gen.json",
				rfqRow: "coremon_rfq_row.testnet.gen.json",
			},
		},
	},
}

type lcdValidatorsResponse struct {
	Validators []lcdValidator `json:"validators"`
	Pagination struct {
		NextKey string `json:"next_key"`
		Total   string `json:"total"`
	} `json:"pagination"`
}

type lcdValidator struct {
	ConsensusPubKey struct {
		Key string `json:"key"`
	} `json:"consensus_pubkey"`
	Description struct {
		Moniker string `json:"moniker"`
	} `json:"description"`
	DelegatorShares string `json:"delegator_shares"`
	Status          string `json:"status"`
}

type validator struct {
	Address string
	Moniker string
	Shares  float64
	Status  string
}

type validatorTemplateData struct {
	Address     string
	DisplayName string
	QueryValue  string
}

// errorTemplateData is an entry of errors.json, the "<codespace>:<code>" to description mapping used
// to name error series in dashboards. Regenerate it from injective-core error registry
// (make gen-error-docs) when new errors are registered.
type errorTemplateData struct {
	Codespace   string `json:"codespace"`
	Code        uint32 `json:"code"`
	Description string `json:"description"`
}

func (e errorTemplateData) SeriesName() string {
	return fmt.Sprintf("%s:%d", e.Codespace, e.Code)
}

func (e errorTemplateData) DisplayName() string {
	return fmt.Sprintf("%s(%d): %s", e.Codespace, e.Code, e.Description)
}

type dashboardTemplateData struct {
	DatasourceUID  string
	RPCURL         string
	Title          string
	UID            string
	ChainID        string
	Validators     []validatorTemplateData
	ValidatorQuery string
	Errors         []errorTemplateData
}

func main() {
	networkName := flag.String("network", "mainnet", "network profile: mainnet | testnet")
	flag.Parse()

	network, ok := networks[*networkName]
	if !ok {
		fatalf("unknown network %q", *networkName)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	templatesDir, err := findTemplatesDir()
	if err != nil {
		fatalf("%v", err)
	}

	validators, err := fetchValidators(ctx, network.ValidatorLCDURL)
	if err != nil {
		fatalf("fetch validators: %v", err)
	}
	validators = filterValidators(validators, network)
	if len(validators) == 0 {
		fatalf("fetch validators: empty validator set")
	}

	errorsData, err := loadErrors(filepath.Join(templatesDir, "errors.json"))
	if err != nil {
		fatalf("load errors: %v", err)
	}

	templateData := buildValidatorTemplateData(validators)
	dashboardData := dashboardTemplateData{
		DatasourceUID:  network.DatasourceUID,
		RPCURL:         network.RPCURL,
		Title:          network.Title,
		UID:            network.UID,
		ChainID:        network.ChainID,
		Validators:     templateData,
		ValidatorQuery: validatorQuery(templateData),
		Errors:         errorsData,
	}
	for _, dashboard := range network.Dashboards {
		outputPath := filepath.Join(templatesDir, dashboard.output)
		if err := renderDashboardTemplate(
			filepath.Join(templatesDir, dashboard.source),
			outputPath,
			dashboardData,
		); err != nil {
			fatalf("%s: %v", dashboard.source, err)
		}

		if dashboard.rfqRow != "" {
			if err := insertRowAfterFirst(outputPath, filepath.Join(templatesDir, dashboard.rfqRow)); err != nil {
				fatalf("%s: insert %s: %v", dashboard.output, dashboard.rfqRow, err)
			}
		}

		fmt.Printf(
			"generated %s with %d validators\n",
			filepath.Join(templatesDir, dashboard.output),
			len(templateData),
		)
	}
}

func findTemplatesDir() (string, error) {
	candidates := []string{
		".",
		"templates",
	}
	for _, candidate := range candidates {
		fullPath, err := filepath.Abs(candidate)
		if err != nil {
			return "", err
		}
		if fileExists(filepath.Join(fullPath, "coremon_full.json.tpl")) &&
			fileExists(filepath.Join(fullPath, "coremon_public.json.tpl")) {
			return fullPath, nil
		}
	}

	return "", fmt.Errorf("could not locate templates directory")
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func fetchValidators(ctx context.Context, lcdURL string) ([]validator, error) {
	client := &http.Client{Timeout: 20 * time.Second}

	var validators []validator
	nextKey := ""
	for {
		endpoint, err := validatorsEndpoint(lcdURL, nextKey)
		if err != nil {
			return nil, err
		}

		var response lcdValidatorsResponse
		if err := getJSON(ctx, client, endpoint, &response); err != nil {
			return nil, err
		}

		for _, item := range response.Validators {
			address, err := pubKeyToAddress(item.ConsensusPubKey.Key)
			if err != nil {
				return nil, fmt.Errorf("validator %q consensus pubkey: %w", item.Description.Moniker, err)
			}

			shares, err := parseDelegatorShares(item.DelegatorShares)
			if err != nil {
				return nil, fmt.Errorf("validator %q delegator shares: %w", item.Description.Moniker, err)
			}

			validators = append(validators, validator{
				Address: address,
				Moniker: item.Description.Moniker,
				Shares:  shares,
				Status:  item.Status,
			})
		}

		if response.Pagination.NextKey == "" {
			break
		}
		nextKey = response.Pagination.NextKey
	}

	sort.SliceStable(validators, func(i, j int) bool {
		leftBonded := validators[i].Status == "BOND_STATUS_BONDED"
		rightBonded := validators[j].Status == "BOND_STATUS_BONDED"
		if leftBonded != rightBonded {
			return leftBonded
		}
		return validators[i].Shares > validators[j].Shares
	})

	return validators, nil
}

func validatorsEndpoint(lcdURL, nextKey string) (string, error) {
	endpoint, err := url.Parse(strings.TrimSuffix(lcdURL, "/") + "/cosmos/staking/v1beta1/validators")
	if err != nil {
		return "", err
	}

	query := endpoint.Query()
	query.Set("pagination.limit", "200")
	if nextKey != "" {
		query.Set("pagination.key", nextKey)
	}
	endpoint.RawQuery = query.Encode()

	return endpoint.String(), nil
}

func getJSON(ctx context.Context, client *http.Client, endpoint string, target any) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}

	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()

	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		body, _ := io.ReadAll(io.LimitReader(response.Body, 1024))
		return fmt.Errorf("GET %s: %s: %s", endpoint, response.Status, strings.TrimSpace(string(body)))
	}

	decoder := json.NewDecoder(response.Body)
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("decode %s: %w", endpoint, err)
	}

	return nil
}

func filterValidators(validators []validator, network networkProfile) []validator {
	if !network.BondedOnly {
		return validators
	}

	filtered := make([]validator, 0, len(validators))
	for _, item := range validators {
		if item.Status == "BOND_STATUS_BONDED" && item.Shares >= network.MinShares {
			filtered = append(filtered, item)
		}
	}

	return filtered
}

func pubKeyToAddress(base64PubKey string) (string, error) {
	pubKey, err := base64.StdEncoding.DecodeString(base64PubKey)
	if err != nil {
		return "", err
	}

	sum := sha256.Sum256(pubKey)
	address := strings.ToUpper(hex.EncodeToString(sum[:20]))
	return address, nil
}

func parseDelegatorShares(value string) (float64, error) {
	rat, ok := new(big.Rat).SetString(value)
	if !ok {
		return 0, fmt.Errorf("invalid decimal %q", value)
	}

	scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil)
	rat.Quo(rat, new(big.Rat).SetInt(scale))

	shares, _ := rat.Float64()
	return math.Round(shares*1e5) / 1e5, nil
}

func buildValidatorTemplateData(validators []validator) []validatorTemplateData {
	data := make([]validatorTemplateData, 0, len(validators))
	for _, item := range validators {
		displayName := fmt.Sprintf("%s (%s)", item.Moniker, formatShares(item.Shares))
		data = append(data, validatorTemplateData{
			Address:     item.Address,
			DisplayName: displayName,
			QueryValue:  fmt.Sprintf("%s : %s", displayName, item.Address),
		})
	}

	return data
}

func formatShares(shares float64) string {
	switch {
	case shares >= 1e9:
		return fmt.Sprintf("%.2fB", shares/1e9)
	case shares >= 1e6:
		return fmt.Sprintf("%.2fM", shares/1e6)
	case shares >= 1e3:
		return fmt.Sprintf("%.2fK", shares/1e3)
	default:
		return fmt.Sprintf("%.2f", shares)
	}
}

func loadErrors(path string) ([]errorTemplateData, error) {
	source, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	var errs []errorTemplateData
	if err := json.Unmarshal(source, &errs); err != nil {
		return nil, fmt.Errorf("decode %s: %w", path, err)
	}

	sort.SliceStable(errs, func(i, j int) bool {
		if errs[i].Codespace != errs[j].Codespace {
			return errs[i].Codespace < errs[j].Codespace
		}

		return errs[i].Code < errs[j].Code
	})

	return errs, nil
}

func renderDashboardTemplate(sourcePath, outputPath string, data dashboardTemplateData) error {
	tmpl, err := template.New(filepath.Base(sourcePath)).
		Funcs(template.FuncMap{
			"json": jsonTemplateValue,
		}).
		ParseFiles(sourcePath)
	if err != nil {
		return fmt.Errorf("parse template: %w", err)
	}

	var rendered bytes.Buffer
	if err := tmpl.Execute(&rendered, data); err != nil {
		return fmt.Errorf("execute template: %w", err)
	}

	formatted, err := formatJSON(rendered.Bytes())
	if err != nil {
		return err
	}

	if err := os.WriteFile(outputPath, formatted, 0o644); err != nil {
		return err
	}
	if _, err := formatJSONFile(outputPath); err != nil {
		return err
	}

	return nil
}

// insertRowAfterFirst inserts row panels (row header + its panels, laid out from y=0) right before the
// second row of the dashboard, shifting the panels below and assigning fresh panel ids.
func insertRowAfterFirst(dashboardPath, rowPath string) error {
	var dashboard map[string]any
	if err := readJSONFile(dashboardPath, &dashboard); err != nil {
		return err
	}

	var rowPanels []map[string]any
	if err := readJSONFile(rowPath, &rowPanels); err != nil {
		return err
	}

	panelsRaw, _ := dashboard["panels"].([]any)
	panels := make([]map[string]any, 0, len(panelsRaw))
	for _, item := range panelsRaw {
		panel, ok := item.(map[string]any)
		if !ok {
			return fmt.Errorf("unexpected panel %T", item)
		}
		panels = append(panels, panel)
	}

	insertAt := -1
	for idx, panel := range panels {
		if idx > 0 && panel["type"] == "row" {
			insertAt = idx
			break
		}
	}
	if insertAt < 0 {
		return fmt.Errorf("no second row to insert before")
	}

	baseY := gridPosValue(panels[insertAt], "y")
	maxID := 0.0
	for _, panel := range panels {
		maxID = math.Max(maxID, numberValue(panel["id"]))
		if nested, ok := panel["panels"].([]any); ok {
			for _, item := range nested {
				if nestedPanel, ok := item.(map[string]any); ok {
					maxID = math.Max(maxID, numberValue(nestedPanel["id"]))
				}
			}
		}
	}

	rowHeight := 0.0
	for idx, panel := range rowPanels {
		gridPos, ok := panel["gridPos"].(map[string]any)
		if !ok {
			return fmt.Errorf("row panel %d without gridPos", idx)
		}

		rowHeight = math.Max(rowHeight, numberValue(gridPos["y"])+numberValue(gridPos["h"]))
		gridPos["y"] = numberValue(gridPos["y"]) + baseY
		panel["id"] = maxID + float64(idx) + 1
	}

	for _, panel := range panels[insertAt:] {
		if gridPos, ok := panel["gridPos"].(map[string]any); ok {
			gridPos["y"] = numberValue(gridPos["y"]) + rowHeight
		}
	}

	merged := make([]any, 0, len(panels)+len(rowPanels))
	for _, panel := range panels[:insertAt] {
		merged = append(merged, panel)
	}
	for _, panel := range rowPanels {
		merged = append(merged, panel)
	}
	for _, panel := range panels[insertAt:] {
		merged = append(merged, panel)
	}
	dashboard["panels"] = merged

	rendered, err := json.Marshal(dashboard)
	if err != nil {
		return err
	}

	formatted, err := formatJSON(rendered)
	if err != nil {
		return err
	}

	return os.WriteFile(dashboardPath, formatted, 0o644)
}

func readJSONFile(path string, target any) error {
	source, err := os.ReadFile(path)
	if err != nil {
		return err
	}

	if err := json.Unmarshal(source, target); err != nil {
		return fmt.Errorf("decode %s: %w", path, err)
	}

	return nil
}

func gridPosValue(panel map[string]any, key string) float64 {
	gridPos, _ := panel["gridPos"].(map[string]any)
	return numberValue(gridPos[key])
}

func numberValue(value any) float64 {
	number, _ := value.(float64)
	return number
}

func jsonTemplateValue(value any) (string, error) {
	rendered, err := json.Marshal(value)
	if err != nil {
		return "", err
	}

	return string(rendered), nil
}

func formatJSON(source []byte) ([]byte, error) {
	var raw json.RawMessage
	if err := json.Unmarshal(source, &raw); err != nil {
		return nil, fmt.Errorf("validate generated JSON: %w", err)
	}

	formatted, err := json.MarshalIndent(raw, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("format generated JSON: %w", err)
	}

	return append(formatted, '\n'), nil
}

func formatJSONFile(path string) ([]byte, error) {
	source, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	formatted, err := formatJSON(source)
	if err != nil {
		return nil, err
	}

	return formatted, os.WriteFile(path, formatted, 0o644)
}

func validatorQuery(validators []validatorTemplateData) string {
	values := make([]string, 0, len(validators))
	for _, item := range validators {
		values = append(values, item.QueryValue)
	}

	return strings.Join(values, ", ")
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(1)
}
