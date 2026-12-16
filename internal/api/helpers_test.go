package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/roei10101/scanhub/internal/auth"
	"github.com/roei10101/scanhub/internal/scanner"
	"github.com/roei10101/scanhub/internal/store"
	"github.com/roei10101/scanhub/internal/testdb"
)

func init() {
	// Signups hash a password; at the default cost that dominates the
	// test run.
	auth.BcryptCost = bcrypt.MinCost
}

type recordingQueue struct {
	mu       sync.Mutex
	ids      []string
	canceled []string
	fail     error
}

func (q *recordingQueue) Enqueue(_ context.Context, id string) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.fail != nil {
		return q.fail
	}
	q.ids = append(q.ids, id)
	return nil
}

func (q *recordingQueue) PublishCancel(_ context.Context, id string) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.fail != nil {
		return q.fail
	}
	q.canceled = append(q.canceled, id)
	return nil
}

type testServer struct {
	t     *testing.T
	h     http.Handler
	srv   *Server
	queue *recordingQueue
	store *store.Store
}

func newTestServer(t *testing.T) *testServer {
	t.Helper()
	q := &recordingQueue{}
	st := store.New(testdb.New(t))
	s := &Server{
		Store:         st,
		Queue:         q,
		Cancels:       q,
		Tokens:        auth.NewTokens([]byte(strings.Repeat("k", 32)), time.Hour),
		Runners:       scanner.NewRegistry("toolsentry", "injecteval"),
		RefreshTTL:    24 * time.Hour,
		MaxInputBytes: 64 << 10,
		Log:           discard,
	}
	return &testServer{t: t, h: s.Handler(), srv: s, queue: q, store: st}
}

// do sends a request and decodes a JSON response into out when given.
func (ts *testServer) do(method, path, token string, body any, out any) int {
	ts.t.Helper()
	var buf bytes.Buffer
	if s, ok := body.(string); ok {
		buf.WriteString(s)
	} else if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	r := httptest.NewRequest(method, path, &buf)
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	ts.h.ServeHTTP(rec, r)
	if out != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			ts.t.Fatalf("%s %s: decode %q: %v", method, path, rec.Body.String(), err)
		}
	}
	return rec.Code
}

// signup registers a user and returns an access token for them.
func (ts *testServer) signup(email string) string {
	ts.t.Helper()
	creds := map[string]string{"email": email, "password": "correct horse battery"}
	if c := ts.do("POST", "/v1/auth/register", "", creds, nil); c != http.StatusCreated {
		ts.t.Fatalf("register %s: status %d", email, c)
	}
	var tok tokenResponse
	if c := ts.do("POST", "/v1/auth/login", "", creds, &tok); c != http.StatusOK {
		ts.t.Fatalf("login %s: status %d", email, c)
	}
	return tok.AccessToken
}
