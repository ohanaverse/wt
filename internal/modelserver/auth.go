package modelserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/ohanaverse/local-ai-setup/wt/internal/modelapi"
	"github.com/ohanaverse/local-ai-setup/wt/internal/modelgateway"
	"github.com/ohanaverse/local-ai-setup/wt/internal/tokenfile"
)

// tokenCreateCmd creates a token file, the way out of a missing or empty one.
const tokenCreateCmd = "umask 077; head -c 32 /dev/urandom | base64 > PATH"

// LoadToken reads the shared bearer token from path (see tokenfile.Load) and
// words a failure for the server: it names --token-file and the recipe that
// creates a token file.
func LoadToken(path string) (string, error) {
	tok, err := tokenfile.Load(path)
	if err == nil {
		return tok, nil
	}
	var te *tokenfile.Error
	if !errors.As(err, &te) {
		return "", err
	}
	switch te.Kind {
	case tokenfile.KindStat:
		return "", fmt.Errorf("token file %s: %s (create one with '%s' or pass --token-file PATH)", path, te.Detail, tokenCreateCmd)
	case tokenfile.KindRead:
		return "", fmt.Errorf("token file %s: %s (check its permissions or pass --token-file PATH)", path, te.Detail)
	case tokenfile.KindEmpty:
		return "", fmt.Errorf("token file %s is empty (create a token with '%s')", path, tokenCreateCmd)
	}
	return "", err
}

// writeError writes the APIError body every non-2xx control response carries.
func writeError(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(modelapi.APIError{Error: modelapi.ErrorObject{Message: msg, Code: code}})
}

// TokenName returns the name of the token that authenticated the request
// ("" when none did), on the control API and on /v1 alike: both store it under
// modelgateway's one context key.
func TokenName(ctx context.Context) string { return modelgateway.TokenName(ctx) }

// adminKey is the request-context key requireToken stores the matched entry's
// admin grant under. Absent means not admin: a handler that runs without
// requireToken in front of it is refused by requireAdmin, never allowed.
type adminKey struct{}

// grantsKey is the request-context key requireToken stores the matched
// entry's grants under, for the ping to report.
type grantsKey struct{}

// grantsOf returns the grants of the token that authenticated the request
// (both false when none did).
func grantsOf(ctx context.Context) modelapi.TokenGrants {
	v, _ := ctx.Value(grantsKey{}).(modelapi.TokenGrants)
	return v
}

// isAdmin reports whether the token that authenticated the request holds the
// admin grant.
func isAdmin(ctx context.Context) bool {
	v, _ := ctx.Value(adminKey{}).(bool)
	return v
}

// requireAdmin wraps a control handler that acts on state shared with other
// clients (stop a model, cancel a job): a token without the admin grant gets
// 403 forbidden_scope and next never runs. It sits behind requireToken, so an
// unknown token has already been the generic 401 and the 403 only tells a
// holder of a valid token what it already knows.
func requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !isAdmin(r.Context()) {
			writeError(w, http.StatusForbidden, modelapi.CodeForbiddenScope, modelapi.MsgForbiddenScope)
			return
		}
		next(w, r)
	}
}

// requireToken wraps next so a request without a current token is a 401 and
// next never runs. The matched entry's name goes in the request context.
func requireToken(src tokenfile.Source, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		var e tokenfile.Entry
		// An empty value never authenticates, as in the gateway.
		ok = ok && got != ""
		if ok {
			if st := src.Current(); st != nil {
				e, ok = st.Match(got)
			} else {
				ok = false
			}
		}
		if !ok {
			writeError(w, http.StatusUnauthorized, modelapi.CodeUnauthorized, modelapi.MsgUnauthorized)
			return
		}
		ctx := context.WithValue(modelgateway.WithTokenName(r.Context(), e.Name), adminKey{}, e.Admin)
		ctx = context.WithValue(ctx, grantsKey{}, modelapi.TokenGrants{HeaderMode: e.HeaderMode, Admin: e.Admin})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}
