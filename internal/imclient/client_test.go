package imclient

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aurosk-star/aurosk-im/internal/imapi"
)

func writeJSON(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

func checkCommonHeaders(t *testing.T, r *http.Request) {
	t.Helper()
	if got := r.Header.Get(imapi.HeaderAppID); got != "test-app" {
		t.Fatalf("X-App-Id = %q, want test-app", got)
	}
	if got := r.Header.Get(imapi.HeaderAppKey); got != "test-key" {
		t.Fatalf("X-App-Key = %q, want test-key", got)
	}
	if got := r.Header.Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", got)
	}
}

func newTestClient(t *testing.T, handler http.HandlerFunc, opts ...Option) (*httptest.Server, *Client) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	client := NewClient(srv.URL, "test-app", "test-key", opts...)
	return srv, client
}

func TestNewClientDefaults(t *testing.T) {
	c := NewClient("http://example.com///", "id", "key")
	if c.baseURL != "http://example.com" {
		t.Fatalf("baseURL = %q, want http://example.com", c.baseURL)
	}
	if c.timeout != 10*time.Second {
		t.Fatalf("timeout = %v, want 10s", c.timeout)
	}
	if c.httpClient == nil {
		t.Fatal("httpClient is nil")
	}
}

func TestUpsertUser(t *testing.T) {
	_, client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		checkCommonHeaders(t, r)
		if r.Method != http.MethodPut {
			t.Fatalf("method = %s, want PUT", r.Method)
		}
		if got := r.URL.EscapedPath(); got != "/api/im/v1/users/user%2F1" {
			t.Fatalf("path = %q", got)
		}
		var p imapi.UserProfile
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		if p.Nickname != "小明" || p.Avatar != "http://a" || p.Status != "online" {
			t.Fatalf("profile = %+v", p)
		}
		writeJSON(w, http.StatusOK, `{"code":0,"msg":"ok","data":null}`)
	})

	err := client.UpsertUser(context.Background(), "user/1", imapi.UserProfile{
		Nickname: "小明",
		Avatar:   "http://a",
		Status:   "online",
	})
	if err != nil {
		t.Fatalf("UpsertUser: %v", err)
	}
}

func TestIssueToken(t *testing.T) {
	_, client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		checkCommonHeaders(t, r)
		if r.Method != http.MethodPost {
			t.Fatalf("method = %s, want POST", r.Method)
		}
		if r.URL.Path != "/api/im/v1/users/123/token" {
			t.Fatalf("path = %q", r.URL.Path)
		}
		writeJSON(w, http.StatusOK, `{"code":0,"msg":"ok","data":{"token":"tok-1","expires_at":"2026-01-01T00:00:00Z"}}`)
	})

	res, err := client.IssueToken(context.Background(), "123")
	if err != nil {
		t.Fatalf("IssueToken: %v", err)
	}
	if res.Token != "tok-1" || res.ExpiresAt != "2026-01-01T00:00:00Z" {
		t.Fatalf("token response = %+v", res)
	}
}

func TestRevokeToken(t *testing.T) {
	_, client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		checkCommonHeaders(t, r)
		if r.Method != http.MethodPost {
			t.Fatalf("method = %s, want POST", r.Method)
		}
		if got := r.URL.EscapedPath(); got != "/api/im/v1/users/user%2F1/logout" {
			t.Fatalf("path = %q", got)
		}
		writeJSON(w, http.StatusOK, `{"code":0,"msg":"ok","data":null}`)
	})

	if err := client.RevokeToken(context.Background(), "user/1"); err != nil {
		t.Fatalf("RevokeToken: %v", err)
	}
}

func TestSendSystemMessage(t *testing.T) {
	t.Run("with idempotency key", func(t *testing.T) {
		_, client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			checkCommonHeaders(t, r)
			if r.Method != http.MethodPost {
				t.Fatalf("method = %s, want POST", r.Method)
			}
			if r.URL.Path != "/api/im/v1/messages/system" {
				t.Fatalf("path = %q", r.URL.Path)
			}
			if got := r.Header.Get("Idempotency-Key"); got != "idem-1" {
				t.Fatalf("Idempotency-Key = %q", got)
			}
			var req imapi.SystemMessageRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Fatalf("decode body: %v", err)
			}
			if req.FromUID != "sys" || req.ToUID != "u1" || req.Type != imapi.MessageTypeSystem || req.Content != "hello" {
				t.Fatalf("request = %+v", req)
			}
			writeJSON(w, http.StatusOK, `{"code":0,"msg":"ok","data":{"message_id":11,"conversation_id":22,"seq":3,"created_at":"t","client_msg_id":"c1"}}`)
		})

		res, err := client.SendSystemMessage(context.Background(), imapi.SystemMessageRequest{
			FromUID: "sys",
			ToUID:   "u1",
			Type:    imapi.MessageTypeSystem,
			Content: "hello",
		}, "idem-1")
		if err != nil {
			t.Fatalf("SendSystemMessage: %v", err)
		}
		if res.MessageID != 11 || res.ConversationID != 22 || res.Seq != 3 || res.CreatedAt != "t" || res.ClientMsgID != "c1" {
			t.Fatalf("result = %+v", res)
		}
	})

	t.Run("without idempotency key", func(t *testing.T) {
		_, client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			if got := r.Header.Get("Idempotency-Key"); got != "" {
				t.Fatalf("Idempotency-Key = %q, want empty", got)
			}
			writeJSON(w, http.StatusOK, `{"code":0,"msg":"ok","data":{"message_id":1}}`)
		})

		if _, err := client.SendSystemMessage(context.Background(), imapi.SystemMessageRequest{}, ""); err != nil {
			t.Fatalf("SendSystemMessage: %v", err)
		}
	})
}

func TestPush(t *testing.T) {
	t.Run("delivered true with map payload", func(t *testing.T) {
		_, client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			checkCommonHeaders(t, r)
			if r.Method != http.MethodPost {
				t.Fatalf("method = %s, want POST", r.Method)
			}
			if r.URL.Path != "/api/im/v1/push" {
				t.Fatalf("path = %q", r.URL.Path)
			}
			var body struct {
				UID     string          `json:"uid"`
				Payload json.RawMessage `json:"payload"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatalf("decode body: %v", err)
			}
			if body.UID != "u1" {
				t.Fatalf("uid = %q", body.UID)
			}
			var payload map[string]any
			if err := json.Unmarshal(body.Payload, &payload); err != nil {
				t.Fatalf("decode payload: %v", err)
			}
			if payload["kind"] != "notif" {
				t.Fatalf("payload = %v", payload)
			}
			writeJSON(w, http.StatusOK, `{"code":0,"msg":"ok","data":{"delivered":true}}`)
		})

		delivered, err := client.Push(context.Background(), "u1", map[string]any{"kind": "notif"})
		if err != nil {
			t.Fatalf("Push: %v", err)
		}
		if !delivered {
			t.Fatal("delivered = false, want true")
		}
	})

	t.Run("delivered false with raw payload", func(t *testing.T) {
		_, client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			var body struct {
				UID     string          `json:"uid"`
				Payload json.RawMessage `json:"payload"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatalf("decode body: %v", err)
			}
			if string(body.Payload) != `{"foo":"bar","n":1}` {
				t.Fatalf("raw payload = %s", string(body.Payload))
			}
			writeJSON(w, http.StatusOK, `{"code":0,"msg":"ok","data":{"delivered":false}}`)
		})

		delivered, err := client.Push(context.Background(), "u2", json.RawMessage(`{"foo":"bar","n":1}`))
		if err != nil {
			t.Fatalf("Push: %v", err)
		}
		if delivered {
			t.Fatal("delivered = true, want false")
		}
	})
}

func TestBlocks(t *testing.T) {
	var calls []string
	_, client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		checkCommonHeaders(t, r)
		calls = append(calls, r.Method+" "+r.URL.EscapedPath())
		writeJSON(w, http.StatusOK, `{"code":0,"msg":"ok","data":null}`)
	})

	if err := client.SetBlock(context.Background(), "a/1", "b 2"); err != nil {
		t.Fatalf("SetBlock: %v", err)
	}
	if err := client.DeleteBlock(context.Background(), "a/1", "b 2"); err != nil {
		t.Fatalf("DeleteBlock: %v", err)
	}

	want := []string{
		"PUT /api/im/v1/blocks/a%2F1/b%202",
		"DELETE /api/im/v1/blocks/a%2F1/b%202",
	}
	if len(calls) != len(want) {
		t.Fatalf("calls = %v, want %v", calls, want)
	}
	for i := range want {
		if calls[i] != want[i] {
			t.Fatalf("call[%d] = %q, want %q", i, calls[i], want[i])
		}
	}
}

func TestMutes(t *testing.T) {
	var calls []string
	_, client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		checkCommonHeaders(t, r)
		calls = append(calls, r.Method+" "+r.URL.EscapedPath())
		if r.Method == http.MethodPut {
			var req imapi.MuteRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Fatalf("decode body: %v", err)
			}
			if req.MutedUntil != "2026-12-31T00:00:00Z" || req.Reason != "spam" {
				t.Fatalf("mute req = %+v", req)
			}
		}
		writeJSON(w, http.StatusOK, `{"code":0,"msg":"ok","data":null}`)
	})

	if err := client.SetMute(context.Background(), "u/1", imapi.MuteRequest{
		MutedUntil: "2026-12-31T00:00:00Z",
		Reason:     "spam",
	}); err != nil {
		t.Fatalf("SetMute: %v", err)
	}
	if err := client.DeleteMute(context.Background(), "u/1"); err != nil {
		t.Fatalf("DeleteMute: %v", err)
	}

	want := []string{
		"PUT /api/im/v1/mutes/u%2F1",
		"DELETE /api/im/v1/mutes/u%2F1",
	}
	if len(calls) != len(want) {
		t.Fatalf("calls = %v, want %v", calls, want)
	}
	for i := range want {
		if calls[i] != want[i] {
			t.Fatalf("call[%d] = %q, want %q", i, calls[i], want[i])
		}
	}
}

func TestRateLimitConfig(t *testing.T) {
	_, client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		checkCommonHeaders(t, r)
		if r.URL.Path != "/api/im/v1/config/rate-limit" {
			t.Fatalf("path = %q", r.URL.Path)
		}
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, http.StatusOK, `{"code":0,"msg":"ok","data":{"per_minute":30,"per_day":1000}}`)
		case http.MethodPut:
			var cfg imapi.RateLimitConfig
			if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
				t.Fatalf("decode body: %v", err)
			}
			if cfg.PerMinute != 10 || cfg.PerDay != 200 {
				t.Fatalf("cfg = %+v", cfg)
			}
			writeJSON(w, http.StatusOK, `{"code":0,"msg":"ok","data":null}`)
		default:
			t.Fatalf("unexpected method %s", r.Method)
		}
	})

	cfg, err := client.GetRateLimitConfig(context.Background())
	if err != nil {
		t.Fatalf("GetRateLimitConfig: %v", err)
	}
	if cfg.PerMinute != 30 || cfg.PerDay != 1000 {
		t.Fatalf("cfg = %+v", cfg)
	}
	if err := client.UpdateRateLimitConfig(context.Background(), imapi.RateLimitConfig{PerMinute: 10, PerDay: 200}); err != nil {
		t.Fatalf("UpdateRateLimitConfig: %v", err)
	}
}

func TestPullEvents(t *testing.T) {
	_, client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		checkCommonHeaders(t, r)
		if r.Method != http.MethodGet {
			t.Fatalf("method = %s, want GET", r.Method)
		}
		if r.URL.Path != "/api/im/v1/events" {
			t.Fatalf("path = %q", r.URL.Path)
		}
		if got := r.URL.Query().Get("after"); got != "42" {
			t.Fatalf("after = %q, want 42", got)
		}
		if got := r.URL.Query().Get("limit"); got != "7" {
			t.Fatalf("limit = %q, want 7", got)
		}
		writeJSON(w, http.StatusOK, `{"code":0,"msg":"ok","data":{"events":[{"id":43,"type":"message.created","payload":{"x":1},"created_at":"t"}],"next_cursor":43,"has_more":true}}`)
	})

	res, err := client.PullEvents(context.Background(), 42, 7)
	if err != nil {
		t.Fatalf("PullEvents: %v", err)
	}
	if len(res.Events) != 1 || res.Events[0].ID != 43 || res.Events[0].Type != imapi.EventMessageCreated {
		t.Fatalf("events = %+v", res.Events)
	}
	if res.NextCursor != 43 || !res.HasMore {
		t.Fatalf("cursor=%d has_more=%v", res.NextCursor, res.HasMore)
	}
}

func TestHealth(t *testing.T) {
	t.Run("envelope ok", func(t *testing.T) {
		_, client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			checkCommonHeaders(t, r)
			if r.Method != http.MethodGet || r.URL.Path != "/api/im/v1/health" {
				t.Fatalf("request = %s %s", r.Method, r.URL.Path)
			}
			writeJSON(w, http.StatusOK, `{"code":0,"msg":"ok","data":{"status":"ok"}}`)
		})
		if err := client.Health(context.Background()); err != nil {
			t.Fatalf("Health: %v", err)
		}
	})

	t.Run("plain ok", func(t *testing.T) {
		_, client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, `ok`)
		})
		if err := client.Health(context.Background()); err != nil {
			t.Fatalf("Health: %v", err)
		}
	})

	t.Run("empty ok", func(t *testing.T) {
		_, client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		})
		if err := client.Health(context.Background()); err != nil {
			t.Fatalf("Health: %v", err)
		}
	})

	t.Run("business error", func(t *testing.T) {
		_, client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, `{"code":500,"msg":"unhealthy","data":null}`)
		})
		err := client.Health(context.Background())
		if err == nil || !strings.Contains(err.Error(), "unhealthy") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("non 2xx", func(t *testing.T) {
		_, client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusServiceUnavailable, `down`)
		})
		err := client.Health(context.Background())
		if err == nil || !strings.Contains(err.Error(), "503") {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestBusinessError(t *testing.T) {
	_, client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, `{"code":1001,"msg":"用户不存在","data":null}`)
	})
	err := client.UpsertUser(context.Background(), "u1", imapi.UserProfile{})
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "1001") || !strings.Contains(err.Error(), "用户不存在") {
		t.Fatalf("err = %v", err)
	}
}

func TestNon2xxError(t *testing.T) {
	longBody := strings.Repeat("x", maxErrorBody*2)
	_, client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(longBody))
	})
	_, err := client.IssueToken(context.Background(), "u1")
	if err == nil {
		t.Fatal("expected error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "500") {
		t.Fatalf("err missing status code: %v", err)
	}
	if !strings.Contains(msg, "...") {
		t.Fatalf("err body not truncated: %v", err)
	}
	if len(msg) >= len(longBody) {
		t.Fatalf("err message too long: len=%d", len(msg))
	}
}

func TestDecodeErrors(t *testing.T) {
	t.Run("invalid envelope json", func(t *testing.T) {
		_, client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, `not-json`)
		})
		if _, err := client.IssueToken(context.Background(), "u1"); err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("invalid data json", func(t *testing.T) {
		_, client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, `{"code":0,"msg":"ok","data":"oops"}`)
		})
		if _, err := client.GetRateLimitConfig(context.Background()); err == nil {
			t.Fatal("expected error")
		}
	})
}

func TestTimeout(t *testing.T) {
	_, client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(2 * time.Second):
		case <-r.Context().Done():
		}
	}, WithTimeout(30*time.Millisecond))

	err := client.Health(context.Background())
	if err == nil {
		t.Fatal("expected timeout error")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want context deadline exceeded", err)
	}
}

func TestUnreachable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := srv.URL
	srv.Close()

	client := NewClient(url, "test-app", "test-key")
	if err := client.Health(context.Background()); err == nil {
		t.Fatal("expected connection error")
	}
}

func TestTrailingSlashBaseURL(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		writeJSON(w, http.StatusOK, `{"code":0,"msg":"ok","data":null}`)
	}))
	t.Cleanup(srv.Close)

	client := NewClient(srv.URL+"///", "test-app", "test-key")
	if err := client.DeleteBlock(context.Background(), "a", "b"); err != nil {
		t.Fatalf("DeleteBlock: %v", err)
	}
	if gotPath != "/api/im/v1/blocks/a/b" {
		t.Fatalf("path = %q", gotPath)
	}
}

func TestWithHTTPClient(t *testing.T) {
	var calls int32
	hc := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			atomic.AddInt32(&calls, 1)
			if r.Header.Get(imapi.HeaderAppID) != "test-app" {
				t.Fatalf("X-App-Id = %q", r.Header.Get(imapi.HeaderAppID))
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{"code":0,"msg":"ok","data":{"delivered":true}}`)),
				Request:    r,
			}, nil
		}),
	}
	client := NewClient("http://example.invalid", "test-app", "test-key", WithHTTPClient(hc))
	delivered, err := client.Push(context.Background(), "u1", map[string]any{"a": 1})
	if err != nil {
		t.Fatalf("Push: %v", err)
	}
	if !delivered {
		t.Fatal("delivered = false, want true")
	}
	if atomic.LoadInt32(&calls) != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestEmptyDeleteResponse(t *testing.T) {
	_, client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	if err := client.DeleteMute(context.Background(), "u1"); err != nil {
		t.Fatalf("DeleteMute: %v", err)
	}
}

func TestNewClientWithNilOption(t *testing.T) {
	c := NewClient("http://example.com", "id", "key", nil)
	if c.baseURL != "http://example.com" {
		t.Fatalf("baseURL = %q", c.baseURL)
	}
}

func TestWithHTTPClientNilIgnored(t *testing.T) {
	c := NewClient("http://example.com", "id", "key", WithHTTPClient(nil))
	if c.httpClient == nil {
		t.Fatal("httpClient is nil")
	}
}
