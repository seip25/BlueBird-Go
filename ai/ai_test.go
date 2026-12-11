package ai_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/seip25/bluebird-go/ai"
)

func TestMaskPII(t *testing.T) {
	in := "Contact ana@example.com or +54 11 4555-1234, card 4532-1111-2222-3333, IP 192.168.1.10"
	out := ai.MaskPII(in)
	for _, secret := range []string{"ana@example.com", "4555-1234", "4532-1111-2222-3333", "192.168.1.10"} {
		if strings.Contains(out, secret) {
			t.Fatalf("PII not redacted (%s): %s", secret, out)
		}
	}
}

func TestGeminiCompleteAndStreamWithPIIMasking(t *testing.T) {
	var sentBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-goog-api-key") != "test-key" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		b, _ := io.ReadAll(r.Body)
		sentBody = string(b)

		if strings.Contains(r.URL.Path, "streamGenerateContent") {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"Hola \"}]}}]}\n\n")
			fmt.Fprint(w, "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"mundo\"}]}}]}\n\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []map[string]any{
				{"content": map[string]any{"parts": []map[string]string{{"text": "Respuesta OK"}}}},
			},
		})
	}))
	defer srv.Close()

	client := ai.New(ai.Config{
		Provider:   ai.ProviderGemini,
		APIKey:     "test-key",
		Model:      "gemini-2.5-flash",
		BaseURL:    srv.URL,
		MaskPII:    true,
		HTTPClient: srv.Client(),
	})

	resp, err := client.Complete(context.Background(), ai.Request{Prompt: "Mi email es juan@test.com"})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if resp.Text != "Respuesta OK" {
		t.Fatalf("unexpected text: %q", resp.Text)
	}
	if strings.Contains(sentBody, "juan@test.com") || !strings.Contains(sentBody, "[REDACTED_EMAIL]") {
		t.Fatalf("expected PII masked in outbound body: %s", sentBody)
	}

	sseRec := httptest.NewRecorder()
	if err := client.StreamSSE(sseRec, httptest.NewRequest(http.MethodPost, "/ai/chat", nil), ai.Request{Prompt: "Saludar"}); err != nil {
		t.Fatalf("StreamSSE: %v", err)
	}
	body := sseRec.Body.String()
	if !strings.Contains(body, `"Hola "`) || !strings.Contains(body, `"mundo"`) || !strings.Contains(body, "event: done") {
		t.Fatalf("unexpected SSE stream: %s", body)
	}
}
