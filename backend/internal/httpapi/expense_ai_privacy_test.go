package httpapi

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSearchRequiresExplicitExternalPermission(t *testing.T) {
	for _, raw := range []string{`{}`, `{"allow_external_ai":false}`, `{"allow_external_ai":null}`} {
		var req expenseAISearchRequest
		if err := json.Unmarshal([]byte(raw), &req); err != nil || req.AllowExternalAI {
			t.Fatal(raw)
		}
	}
}
func TestExpensePromptUsesLocalIDsAndMinimizesData(t *testing.T) {
	items := []CostItemDTO{{ID: "secret-row", Title: "Цемент", Description: "test@example.com", Amount: 543219, Currency: "KGS", SpentAt: "2026-12-01", Vendor: "+996 700 000 111"}}
	prompt, err := buildExpenseAIPrompt("тест +996700123456", items)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"secret-row", "test@example.com", "543219", "KGS", "2026-12-01", "700 000", "700123456"} {
		if strings.Contains(prompt, s) {
			t.Fatal("sensitive field in prompt")
		}
	}
	if !strings.Contains(prompt, "Цемент") {
		t.Fatal("title missing")
	}
	got := restoreExpenseIDs(expenseAIModelResponse{SelectedIDs: []string{"0", "-1", "1", "2", "secret-row"}}, items)
	if len(got.SelectedIDs) != 1 || got.SelectedIDs[0] != "secret-row" {
		t.Fatal(got.SelectedIDs)
	}
}
