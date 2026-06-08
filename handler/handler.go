package handler

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"sync"
	"time"

	"llmbridge/config"
	"llmbridge/wallet"
)

const (
	inputPriceBDT  = 0.000018
	outputPriceBDT = 0.000072
	sessionCookie  = "llmbridge_session"
)

type Handler struct {
	cfg       *config.Config
	wallet    *wallet.Wallet
	initial   float64
	indexHTML []byte
	sessions  sessionStore
}

type sessionStore struct {
	mu   sync.Mutex
	data map[string][]message
}

func (s *sessionStore) get(id string) []message {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.data[id]) == 0 {
		return nil
	}
	out := make([]message, len(s.data[id]))
	copy(out, s.data[id])
	return out
}

func (s *sessionStore) append(id string, msgs ...message) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data[id] = append(s.data[id], msgs...)
}

func (s *sessionStore) clear(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.data, id)
}

func newSessionID() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func sessionID(r *http.Request) string {
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return ""
	}
	return c.Value
}

func New(cfg *config.Config, w *wallet.Wallet, initial float64, indexHTML []byte) *Handler {
	return &Handler{
		cfg:       cfg,
		wallet:    w,
		initial:   initial,
		indexHTML: indexHTML,
		sessions:  sessionStore{data: make(map[string][]message)},
	}
}

type chatRequest struct {
	Message string `json:"message"`
	Model   string `json:"model"`
}

type chatResponse struct {
	Reply        string         `json:"reply"`
	InputTokens  int            `json:"input_tokens"`
	OutputTokens int            `json:"output_tokens"`
	CostBDT      float64        `json:"cost_bdt"`
	Balance      float64        `json:"balance"`
	History      []wallet.Entry `json:"history"`
	Provider     string         `json:"provider"`
	TurnCount    int            `json:"turn_count"`
}

type bifrostRequest struct {
	Model    string    `json:"model"`
	Messages []message `json:"messages"`
}

type message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type bifrostResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
}

func (h *Handler) Index(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html")
	w.Write(h.indexHTML)
}

func (h *Handler) Chat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req chatRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Message == "" {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}

	sid := sessionID(r)
	if sid == "" {
		sid = newSessionID()
		http.SetCookie(w, &http.Cookie{
			Name:     sessionCookie,
			Value:    sid,
			Path:     "/",
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
		})
	}

	model := req.Model
	if model == "" {
		model = h.cfg.DefaultModel
	}

	history := h.sessions.get(sid)
	history = append(history, message{Role: "user", Content: req.Message})

	payload, _ := json.Marshal(bifrostRequest{Model: model, Messages: history})

	log.Printf("[Step 2] → Bifrost  model=%s  turns=%d", model, len(history))

	httpClient := &http.Client{Timeout: 60 * time.Second}
	httpReq, _ := http.NewRequest(http.MethodPost, h.cfg.BifrostURL, bytes.NewReader(payload))
	httpReq.Header.Set("Content-Type", "application/json")
	if apiKey := os.Getenv("API_KEY"); apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+apiKey)
	}

	log.Printf("[Step 3] Bifrost → %s", model)
	resp, err := httpClient.Do(httpReq)
	if err != nil {
		http.Error(w, "bifrost unreachable: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	var br bifrostResponse
	rawBody, _ := io.ReadAll(resp.Body)
	log.Printf("[Bifrost raw response] %s", string(rawBody))
	if err := json.Unmarshal(rawBody, &br); err != nil {
		http.Error(w, "bad response from bifrost", http.StatusInternalServerError)
		return
	}

	reply := ""
	if len(br.Choices) > 0 {
		reply = br.Choices[0].Message.Content
	}

	h.sessions.append(sid, message{Role: "user", Content: req.Message}, message{Role: "assistant", Content: reply})

	inputTokens := br.Usage.PromptTokens
	outputTokens := br.Usage.CompletionTokens
	cost := float64(inputTokens)*inputPriceBDT + float64(outputTokens)*outputPriceBDT

	log.Printf("[Step 4] ← %d input + %d output tokens", inputTokens, outputTokens)
	log.Printf("[Step 5] → Lago  input=%d output=%d cost=%.6f BDT", inputTokens, outputTokens, cost)

	balance, walletHistory := h.wallet.Debit(cost, wallet.Entry{
		UserMsg:      req.Message,
		AssistantMsg: reply,
		InputTokens:  inputTokens,
		OutputTokens: outputTokens,
		CostBDT:      cost,
		Provider:     model,
		Timestamp:    time.Now().Format("15:04:05"),
	})

	log.Printf("[Step 6] debited %.6f BDT  balance=%.4f BDT", cost, balance)

	turns := h.sessions.get(sid)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(chatResponse{
		Reply:        reply,
		InputTokens:  inputTokens,
		OutputTokens: outputTokens,
		CostBDT:      cost,
		Balance:      balance,
		History:      walletHistory,
		Provider:     model,
		TurnCount:    len(turns) / 2,
	})
}

func (h *Handler) Topup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Amount float64 `json:"amount"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Amount <= 0 {
		http.Error(w, "invalid amount", http.StatusBadRequest)
		return
	}
	balance := h.wallet.Topup(req.Amount)
	log.Printf("[MFS topup] +%.2f BDT  balance=%.4f BDT", req.Amount, balance)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"balance":   balance,
		"topped_up": req.Amount,
	})
}

func (h *Handler) Reset(w http.ResponseWriter, r *http.Request) {
	if sid := sessionID(r); sid != "" {
		h.sessions.clear(sid)
	}
	h.wallet.Reset(h.initial)
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprintf(w, `{"balance":%.2f}`, h.initial)
}

func (h *Handler) Config(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"default_model": h.cfg.DefaultModel,
		"providers":     h.cfg.Providers,
	})
}
