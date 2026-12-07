package handler_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/delivery/http/handler"
	"github.com/nils-witt/universal-go-api/internal/domain"
)

type fakeLogouts struct {
	err   error
	token string
}

func (f *fakeLogouts) BackchannelLogout(_ context.Context, rawToken string) error {
	f.token = rawToken
	return f.err
}

func TestBackchannelLogout(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		form      url.Values
		err       error
		wantCode  int
		wantError string
	}{
		{"applied", url.Values{"logout_token": {logoutToken}}, nil, http.StatusOK, ""},
		{"missing token", url.Values{}, nil, http.StatusBadRequest, "invalid_request"},
		{"invalid token", url.Values{"logout_token": {logoutToken}}, domain.ErrInvalid, http.StatusBadRequest, "invalid_request"},
		{"failure", url.Values{"logout_token": {logoutToken}}, errors.New("db down"), http.StatusBadRequest, "server_error"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			logouts := &fakeLogouts{err: tt.err}
			r := gin.New()
			r.POST("/auth/backchannel-logout", handler.NewBackchannelLogoutHandler(logouts).Logout)

			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/auth/backchannel-logout", strings.NewReader(tt.form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)

			if rec.Code != tt.wantCode {
				t.Fatalf("status %d, want %d: %s", rec.Code, tt.wantCode, rec.Body)
			}

			if rec.Header().Get("Cache-Control") != "no-store" {
				t.Errorf("Cache-Control %q", rec.Header().Get("Cache-Control"))
			}

			if tt.wantError != "" {
				var body struct{ Error string }
				if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Error != tt.wantError {
					t.Errorf("body %s, want error %q", rec.Body, tt.wantError)
				}
			}

			if tt.form.Has("logout_token") && logouts.token != logoutToken {
				t.Errorf("token passed %q", logouts.token)
			}
		})
	}
}
