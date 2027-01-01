package litellm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

const testLocalKey = "sk-local-secret-value"

func localKeyClient(t *testing.T, h http.HandlerFunc) *AdminClient {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return &AdminClient{BaseURL: srv.URL, Key: testMasterKey}
}

// TestCreateLocalKeyBody pins the exact request: the metadata flag is what
// stops LiteLLM storing prompt bodies, and the main key authorises it.
func TestCreateLocalKeyBody(t *testing.T) {
	var method, path, auth, body string
	c := localKeyClient(t, func(w http.ResponseWriter, r *http.Request) {
		method, path, auth = r.Method, r.URL.Path, r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		body = string(b)
		_, _ = w.Write([]byte(`{"key":"` + testLocalKey + `"}`))
	})
	key, err := c.CreateLocalKey(context.Background())
	if err != nil || key != testLocalKey {
		t.Fatalf("key %q, err %v", key, err)
	}
	if method != http.MethodPost || path != "/key/generate" || auth != "Bearer "+testMasterKey {
		t.Fatalf("%s %s auth %q", method, path, auth)
	}
	var got, want any
	_ = json.Unmarshal([]byte(body), &got)
	_ = json.Unmarshal([]byte(`{"key_alias":"wt-model-local","metadata":{"store_prompts_in_spend_logs":false}}`), &want)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("body %s", body)
	}
}

// TestCreateLocalKeyErrors pins that a refused or unusable answer is an error
// that quotes neither the answer nor a key, and names the alias conflict.
func TestCreateLocalKeyErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		status     int
		body, want string
	}{
		"refused":  {401, `{"error":"` + testMasterKey + " " + testLocalKey + `"}`, "HTTP 401"},
		"conflict": {400, `{"error":"Key with alias 'wt-model-local' already exists."}`, "already has a key"},
		"no key":   {200, `{"token":"` + testLocalKey + `"}`, "no key"},
		"not json": {200, testLocalKey, "no key"},
	} {
		t.Run(name, func(t *testing.T) {
			c := localKeyClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})
			key, err := c.CreateLocalKey(context.Background())
			if err == nil || key != "" || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("key %q, err %v", key, err)
			}
			if strings.Contains(err.Error(), testMasterKey) || strings.Contains(err.Error(), testLocalKey) {
				t.Fatalf("error quotes a key: %v", err)
			}
		})
	}
}

// TestCheckLocalKey pins what passes as the no-prompts key. Everything but a
// live key whose metadata flag is boolean false fails, since a pass means
// private prompts are sent with this key.
func TestCheckLocalKey(t *testing.T) {
	const off = `"metadata":{"store_prompts_in_spend_logs":false}`
	sum := sha256.Sum256([]byte(testLocalKey))
	hash := hex.EncodeToString(sum[:])
	for name, tc := range map[string]struct {
		status int
		info   string
		ok     bool
	}{
		"false":          {200, `{` + off + `}`, true},
		"live":           {200, `{` + off + `,"blocked":false,"expires":"2999-01-01T00:00:00+00:00","status":"active"}`, true},
		"naive future":   {200, `{` + off + `,"expires":"2999-01-01T00:00:00.123456","blocked":null}`, true},
		"empty extras":   {200, `{"metadata":{"store_prompts_in_spend_logs":false,"logging":[],"guardrails":null,"policies":[],"disable_fallbacks":true},"team_id":null,"project_id":""}`, true},
		"a new key":      {200, `{` + off + `,"aliases":{},"router_settings":{},"policies":[],"organization_id":null,"team_id":null,"config":{},"permissions":{}}`, true},
		"null extras":    {200, `{` + off + `,"aliases":null,"router_settings":null,"policies":null,"organization_id":""}`, true},
		"aliases":        {200, `{` + off + `,"aliases":{"omlx/a":"cloud"}}`, false},
		"odd aliases":    {200, `{` + off + `,"aliases":"x"}`, false},
		"router":         {200, `{` + off + `,"router_settings":{"fallbacks":[]}}`, false},
		"odd router":     {200, `{` + off + `,"router_settings":[]}`, false},
		"key policies":   {200, `{` + off + `,"policies":["x"]}`, false},
		"odd policies":   {200, `{` + off + `,"policies":{}}`, false},
		"organization":   {200, `{` + off + `,"organization_id":"o1"}`, false},
		"a team":         {200, `{` + off + `,"team_id":"t1"}`, false},
		"a project":      {200, `{` + off + `,"project_id":"p1"}`, false},
		"odd team":       {200, `{` + off + `,"team_id":1}`, false},
		"logging":        {200, `{"metadata":{"store_prompts_in_spend_logs":false,"logging":[{"callback_name":"x"}]}}`, false},
		"guardrails":     {200, `{"metadata":{"store_prompts_in_spend_logs":false,"guardrails":["x"]}}`, false},
		"policies":       {200, `{"metadata":{"store_prompts_in_spend_logs":false,"policies":{}}}`, false},
		"fallbacks on":   {200, `{"metadata":{"store_prompts_in_spend_logs":false,"disable_fallbacks":false}}`, false},
		"true":           {200, `{"metadata":{"store_prompts_in_spend_logs":true}}`, false},
		"missing":        {200, `{"metadata":{}}`, false},
		"no metadata":    {200, `{}`, false},
		"string":         {200, `{"metadata":{"store_prompts_in_spend_logs":"false"}}`, false},
		"blocked":        {200, `{` + off + `,"blocked":true}`, false},
		"odd blocked":    {200, `{` + off + `,"blocked":"true"}`, false},
		"expired":        {200, `{` + off + `,"expires":"2000-01-01T00:00:00Z"}`, false},
		"odd expires":    {200, `{` + off + `,"expires":"soon"}`, false},
		"deleted":        {200, `{` + off + `,"status":"deleted"}`, false},
		"archived":       {200, `{` + off + `,"deleted_at":"2000-01-01T00:00:00Z"}`, false},
		"null info":      {200, `null`, false},
		"not found":      {404, `{` + off + `}`, false},
		"error with key": {500, `"` + testLocalKey + testMasterKey + `"`, false},
	} {
		t.Run(name, func(t *testing.T) {
			var query, auth string
			c := localKeyClient(t, func(w http.ResponseWriter, r *http.Request) {
				query, auth = r.Method+" "+r.URL.RequestURI(), r.Header.Get("Authorization")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(`{"key":"x","info":` + tc.info + `}`))
			})
			err := c.CheckLocalKey(context.Background(), testLocalKey)
			if (err == nil) != tc.ok {
				t.Fatalf("err %v, want ok=%v", err, tc.ok)
			}
			if query != "GET /key/info?key="+hash || auth != "Bearer "+testMasterKey {
				t.Fatalf("query %q auth %q", query, auth)
			}
			if err != nil && (strings.Contains(err.Error(), testLocalKey) || strings.Contains(err.Error(), testMasterKey)) {
				t.Fatalf("error quotes a key: %v", err)
			}
		})
	}
}

// TestCheckLocalKeyWithoutAnAnswer pins that a check that cannot be made
// fails, that the error carries neither key nor the key's hash, and that the
// main key and an empty key never pass.
func TestCheckLocalKeyWithoutAnAnswer(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	c := &AdminClient{BaseURL: srv.URL, Key: testMasterKey}
	sum := sha256.Sum256([]byte(testLocalKey))
	for _, key := range []string{testLocalKey, testMasterKey, ""} {
		err := c.CheckLocalKey(context.Background(), key)
		if err == nil {
			t.Fatalf("key of length %d passed", len(key))
		}
		for _, s := range []string{testLocalKey, testMasterKey, hex.EncodeToString(sum[:])} {
			if strings.Contains(err.Error(), s) {
				t.Fatalf("error quotes a secret: %v", err)
			}
		}
	}
}

// TestDeleteLocalKey pins that a replace deletes by the alias, that nothing to
// delete is not an error, and that any other refusal is.
func TestDeleteLocalKey(t *testing.T) {
	for status, ok := range map[int]bool{200: true, 404: true, 403: false, 500: false} {
		var got string
		c := localKeyClient(t, func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			got = r.Method + " " + r.URL.Path + " " + string(b)
			w.WriteHeader(status)
		})
		if err := c.DeleteLocalKey(context.Background()); (err == nil) != ok {
			t.Fatalf("status %d: err %v", status, err)
		}
		if got != `POST /key/delete {"key_aliases":["wt-model-local"]}` {
			t.Fatalf("request %s", got)
		}
	}
}
