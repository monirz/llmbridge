package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"llmbridge/config"
	"llmbridge/wallet"
)

func newTestHandler(bifrostURL string) *Handler {
	cfg := &config.Config{
		BifrostURL:   bifrostURL,
		DefaultModel: "ollama/qwen2.5:3b",
		Providers: []config.Provider{
			{ID: "ollama", Name: "Ollama", Model: "ollama/qwen2.5:3b"},
		},
	}
	w := wallet.New(100.0)
	return New(cfg, w, 100.0, []byte("<html>test</html>"))
}

func mockBifrost(reply string, inputTokens, outputTokens int) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp := bifrostResponse{}
		resp.Choices = []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		}{{}}
		resp.Choices[0].Message.Content = reply
		resp.Usage.PromptTokens = inputTokens
		resp.Usage.CompletionTokens = outputTokens
		json.NewEncoder(w).Encode(resp)
	}))
}

func TestIndex(t *testing.T) {
	h := newTestHandler("http://localhost")
	rr := httptest.NewRecorder()
	h.Index(rr, httptest.NewRequest(http.MethodGet, "/", nil))
	if rr.Code != http.StatusOK {
		t.Errorf("expected 200, got %d", rr.Code)
	}
	if !strings.Contains(rr.Body.String(), "<html>") {
		t.Error("expected HTML in response body")
	}
}

func TestChat_MethodNotAllowed(t *testing.T) {
	h := newTestHandler("http://localhost")
	rr := httptest.NewRecorder()
	h.Chat(rr, httptest.NewRequest(http.MethodGet, "/chat", nil))
	if rr.Code != http.StatusMethodNotAllowed {
		t.Errorf("expected 405, got %d", rr.Code)
	}
}

func TestChat_EmptyMessage(t *testing.T) {
	h := newTestHandler("http://localhost")
	rr := httptest.NewRecorder()
	body := strings.NewReader(`{"message":""}`)
	h.Chat(rr, httptest.NewRequest(http.MethodPost, "/chat", body))
	if rr.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", rr.Code)
	}
}

func TestChat_InvalidJSON(t *testing.T) {
	h := newTestHandler("http://localhost")
	rr := httptest.NewRecorder()
	body := strings.NewReader(`not json`)
	h.Chat(rr, httptest.NewRequest(http.MethodPost, "/chat", body))
	if rr.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", rr.Code)
	}
}

func TestChat_BifrostUnreachable(t *testing.T) {
	h := newTestHandler("http://127.0.0.1:1")
	rr := httptest.NewRecorder()
	body := strings.NewReader(`{"message":"hello"}`)
	h.Chat(rr, httptest.NewRequest(http.MethodPost, "/chat", body))
	if rr.Code != http.StatusBadGateway {
		t.Errorf("expected 502, got %d", rr.Code)
	}
}

func TestChat_Success(t *testing.T) {
	srv := mockBifrost("hi there", 10, 5)
	defer srv.Close()

	h := newTestHandler(srv.URL)
	rr := httptest.NewRecorder()
	body := strings.NewReader(`{"message":"hello","model":"ollama/qwen2.5:3b"}`)
	h.Chat(rr, httptest.NewRequest(http.MethodPost, "/chat", body))

	if rr.Code != http.StatusOK {
		t.Errorf("expected 200, got %d", rr.Code)
	}

	var resp chatResponse
	if err := json.NewDecoder(rr.Body).Decode(&resp); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if resp.Reply != "hi there" {
		t.Errorf("expected reply 'hi there', got '%s'", resp.Reply)
	}
	if resp.InputTokens != 10 {
		t.Errorf("expected 10 input tokens, got %d", resp.InputTokens)
	}
	if resp.OutputTokens != 5 {
		t.Errorf("expected 5 output tokens, got %d", resp.OutputTokens)
	}
	expectedCost := 10*inputPriceBDT + 5*outputPriceBDT
	if resp.CostBDT != expectedCost {
		t.Errorf("expected cost %f, got %f", expectedCost, resp.CostBDT)
	}
	if resp.Balance != 100.0-expectedCost {
		t.Errorf("expected balance %f, got %f", 100.0-expectedCost, resp.Balance)
	}
	if len(resp.History) != 1 {
		t.Errorf("expected 1 history entry, got %d", len(resp.History))
	}
}

func TestChat_UsesDefaultModel(t *testing.T) {
	srv := mockBifrost("ok", 1, 1)
	defer srv.Close()

	h := newTestHandler(srv.URL)
	rr := httptest.NewRecorder()
	body := strings.NewReader(`{"message":"hello"}`)
	h.Chat(rr, httptest.NewRequest(http.MethodPost, "/chat", body))

	var resp chatResponse
	json.NewDecoder(rr.Body).Decode(&resp)
	if resp.Provider != "ollama/qwen2.5:3b" {
		t.Errorf("expected default model 'ollama/qwen2.5:3b', got '%s'", resp.Provider)
	}
}

func TestReset(t *testing.T) {
	srv := mockBifrost("hi", 10, 10)
	defer srv.Close()

	h := newTestHandler(srv.URL)

	// spend some balance first
	rr := httptest.NewRecorder()
	h.Chat(rr, httptest.NewRequest(http.MethodPost, "/chat", strings.NewReader(`{"message":"hello"}`)))

	// reset
	rr = httptest.NewRecorder()
	h.Reset(rr, httptest.NewRequest(http.MethodPost, "/reset", nil))

	if rr.Code != http.StatusOK {
		t.Errorf("expected 200, got %d", rr.Code)
	}
	if !strings.Contains(rr.Body.String(), "100.00") {
		t.Errorf("expected balance 100.00 after reset, got: %s", rr.Body.String())
	}
}

func TestTopup_Success(t *testing.T) {
	h := newTestHandler("http://localhost")
	rr := httptest.NewRecorder()
	body := strings.NewReader(`{"amount":50}`)
	h.Topup(rr, httptest.NewRequest(http.MethodPost, "/topup", body))
	if rr.Code != http.StatusOK {
		t.Errorf("expected 200, got %d", rr.Code)
	}
	var resp map[string]any
	if err := json.NewDecoder(rr.Body).Decode(&resp); err != nil {
		t.Fatalf("failed to decode topup response: %v", err)
	}
	if resp["balance"] != 150.0 {
		t.Errorf("expected balance 150.0, got %v", resp["balance"])
	}
	if resp["topped_up"] != 50.0 {
		t.Errorf("expected topped_up 50.0, got %v", resp["topped_up"])
	}
}

func TestTopup_InvalidAmount(t *testing.T) {
	h := newTestHandler("http://localhost")
	rr := httptest.NewRecorder()
	body := strings.NewReader(`{"amount":-10}`)
	h.Topup(rr, httptest.NewRequest(http.MethodPost, "/topup", body))
	if rr.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", rr.Code)
	}
}

func TestTopup_MethodNotAllowed(t *testing.T) {
	h := newTestHandler("http://localhost")
	rr := httptest.NewRecorder()
	h.Topup(rr, httptest.NewRequest(http.MethodGet, "/topup", nil))
	if rr.Code != http.StatusMethodNotAllowed {
		t.Errorf("expected 405, got %d", rr.Code)
	}
}

func TestChat_MultiTurn(t *testing.T) {
	srv := mockBifrost("second reply", 20, 10)
	defer srv.Close()

	h := newTestHandler(srv.URL)

	// first turn — no cookie, session created
	rr1 := httptest.NewRecorder()
	req1 := httptest.NewRequest(http.MethodPost, "/chat", strings.NewReader(`{"message":"first"}`))
	h.Chat(rr1, req1)
	if rr1.Code != http.StatusOK {
		t.Fatalf("turn 1 expected 200, got %d", rr1.Code)
	}

	// extract cookie set on first response
	cookie := rr1.Result().Cookies()
	if len(cookie) == 0 {
		t.Fatal("expected session cookie to be set on first turn")
	}

	// second turn — send same session cookie
	rr2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/chat", strings.NewReader(`{"message":"second"}`))
	req2.AddCookie(cookie[0])
	h.Chat(rr2, req2)
	if rr2.Code != http.StatusOK {
		t.Fatalf("turn 2 expected 200, got %d", rr2.Code)
	}

	var resp chatResponse
	if err := json.NewDecoder(rr2.Body).Decode(&resp); err != nil {
		t.Fatalf("failed to decode turn 2 response: %v", err)
	}
	if resp.TurnCount != 2 {
		t.Errorf("expected turn_count 2, got %d", resp.TurnCount)
	}
	if resp.Reply != "second reply" {
		t.Errorf("expected reply 'second reply', got %q", resp.Reply)
	}
}

func TestChat_ResetClearsSession(t *testing.T) {
	srv := mockBifrost("hello", 5, 5)
	defer srv.Close()

	h := newTestHandler(srv.URL)

	// first turn
	rr1 := httptest.NewRecorder()
	req1 := httptest.NewRequest(http.MethodPost, "/chat", strings.NewReader(`{"message":"hi"}`))
	h.Chat(rr1, req1)
	cookie := rr1.Result().Cookies()

	// reset with same cookie
	rr2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/reset", nil)
	if len(cookie) > 0 {
		req2.AddCookie(cookie[0])
	}
	h.Reset(rr2, req2)

	// second turn — session should be empty (turn_count = 1, not 2)
	rr3 := httptest.NewRecorder()
	req3 := httptest.NewRequest(http.MethodPost, "/chat", strings.NewReader(`{"message":"after reset"}`))
	if len(cookie) > 0 {
		req3.AddCookie(cookie[0])
	}
	h.Chat(rr3, req3)

	var resp chatResponse
	json.NewDecoder(rr3.Body).Decode(&resp)
	if resp.TurnCount != 1 {
		t.Errorf("expected turn_count 1 after reset, got %d", resp.TurnCount)
	}
}

func TestChat_FirstTurnCount(t *testing.T) {
	srv := mockBifrost("hi", 5, 5)
	defer srv.Close()

	h := newTestHandler(srv.URL)
	rr := httptest.NewRecorder()
	h.Chat(rr, httptest.NewRequest(http.MethodPost, "/chat", strings.NewReader(`{"message":"hello"}`)))

	var resp chatResponse
	json.NewDecoder(rr.Body).Decode(&resp)
	if resp.TurnCount != 1 {
		t.Errorf("expected turn_count 1 on first message, got %d", resp.TurnCount)
	}
}

func TestChat_EmptyChoices(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(bifrostResponse{})
	}))
	defer srv.Close()

	h := newTestHandler(srv.URL)
	rr := httptest.NewRecorder()
	h.Chat(rr, httptest.NewRequest(http.MethodPost, "/chat", strings.NewReader(`{"message":"hello"}`)))

	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rr.Code)
	}
	var resp chatResponse
	json.NewDecoder(rr.Body).Decode(&resp)
	if resp.Reply != "" {
		t.Errorf("expected empty reply when bifrost returns no choices, got %q", resp.Reply)
	}
}

func TestChat_SessionIsolation(t *testing.T) {
	srv := mockBifrost("pong", 5, 5)
	defer srv.Close()

	h := newTestHandler(srv.URL)

	// session A — one turn
	rrA := httptest.NewRecorder()
	h.Chat(rrA, httptest.NewRequest(http.MethodPost, "/chat", strings.NewReader(`{"message":"ping"}`)))
	cookieA := rrA.Result().Cookies()

	// session B — one turn, different client (no cookie)
	rrB := httptest.NewRecorder()
	h.Chat(rrB, httptest.NewRequest(http.MethodPost, "/chat", strings.NewReader(`{"message":"ping"}`)))
	cookieB := rrB.Result().Cookies()

	// both sessions should be independent: second message in A should be turn 2,
	// and session B cookie must differ from A
	if len(cookieA) > 0 && len(cookieB) > 0 && cookieA[0].Value == cookieB[0].Value {
		t.Error("expected different session IDs for independent clients")
	}

	// second turn in session A → turn_count should be 2
	rrA2 := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/chat", strings.NewReader(`{"message":"second"}`))
	if len(cookieA) > 0 {
		req.AddCookie(cookieA[0])
	}
	h.Chat(rrA2, req)
	var resp chatResponse
	json.NewDecoder(rrA2.Body).Decode(&resp)
	if resp.TurnCount != 2 {
		t.Errorf("expected turn_count 2 for session A second turn, got %d", resp.TurnCount)
	}
}

func TestTopup_Zero(t *testing.T) {
	h := newTestHandler("http://localhost")
	rr := httptest.NewRecorder()
	h.Topup(rr, httptest.NewRequest(http.MethodPost, "/topup", strings.NewReader(`{"amount":0}`)))
	if rr.Code != http.StatusBadRequest {
		t.Errorf("expected 400 for zero amount, got %d", rr.Code)
	}
}

func TestTopup_InvalidJSON(t *testing.T) {
	h := newTestHandler("http://localhost")
	rr := httptest.NewRecorder()
	h.Topup(rr, httptest.NewRequest(http.MethodPost, "/topup", strings.NewReader(`not json`)))
	if rr.Code != http.StatusBadRequest {
		t.Errorf("expected 400 for invalid JSON, got %d", rr.Code)
	}
}

func TestTopup_Accumulates(t *testing.T) {
	h := newTestHandler("http://localhost")

	amounts := []float64{10, 25, 50}
	var lastBalance float64
	for _, a := range amounts {
		rr := httptest.NewRecorder()
		body := strings.NewReader(`{"amount":` + fmt.Sprintf("%g", a) + `}`)
		h.Topup(rr, httptest.NewRequest(http.MethodPost, "/topup", body))
		if rr.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rr.Code)
		}
		var resp map[string]any
		json.NewDecoder(rr.Body).Decode(&resp)
		lastBalance = resp["balance"].(float64)
	}
	// initial 100 + 10 + 25 + 50 = 185
	if lastBalance != 185.0 {
		t.Errorf("expected accumulated balance 185.0, got %f", lastBalance)
	}
}

func TestReset_NoSession(t *testing.T) {
	srv := mockBifrost("hi", 10, 10)
	defer srv.Close()

	h := newTestHandler(srv.URL)
	h.Chat(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/chat", strings.NewReader(`{"message":"spend some"}`)))

	// reset with no cookie
	rr := httptest.NewRecorder()
	h.Reset(rr, httptest.NewRequest(http.MethodPost, "/reset", nil))
	if rr.Code != http.StatusOK {
		t.Errorf("expected 200, got %d", rr.Code)
	}
	if !strings.Contains(rr.Body.String(), "100.00") {
		t.Errorf("expected balance 100.00 after reset, got: %s", rr.Body.String())
	}
}

func TestConfig(t *testing.T) {
	h := newTestHandler("http://localhost")
	rr := httptest.NewRecorder()
	h.Config(rr, httptest.NewRequest(http.MethodGet, "/config", nil))

	if rr.Code != http.StatusOK {
		t.Errorf("expected 200, got %d", rr.Code)
	}

	var resp map[string]any
	if err := json.NewDecoder(rr.Body).Decode(&resp); err != nil {
		t.Fatalf("failed to decode config response: %v", err)
	}
	if resp["default_model"] != "ollama/qwen2.5:3b" {
		t.Errorf("unexpected default_model: %v", resp["default_model"])
	}
	providers, ok := resp["providers"].([]any)
	if !ok || len(providers) != 1 {
		t.Errorf("expected 1 provider, got: %v", resp["providers"])
	}
}
