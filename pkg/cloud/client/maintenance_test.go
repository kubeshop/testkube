package client

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMaintenanceClient(t *testing.T) {
	var gotMethod, gotAuth, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotAuth = r.Method, r.Header.Get("Authorization")
		body, _ := io.ReadAll(r.Body)
		gotBody = string(body)
		require.Equal(t, "/maintenance", r.URL.Path)
		_ = json.NewEncoder(w).Encode(MaintenanceStatus{Mode: "drain", Floor: "none", Override: "drain", UpdatedBy: "admin@example.com"})
	}))
	defer srv.Close()
	c := NewMaintenanceClient(srv.URL, "token")

	status, err := c.Set(context.Background(), "drain")
	require.NoError(t, err)
	assert.Equal(t, http.MethodPut, gotMethod)
	assert.Equal(t, "Bearer token", gotAuth)
	assert.JSONEq(t, `{"mode":"drain"}`, gotBody)
	assert.Equal(t, "drain", status.Mode)
	assert.Equal(t, "admin@example.com", status.UpdatedBy)

	status, err = c.Get(context.Background())
	require.NoError(t, err)
	assert.Equal(t, http.MethodGet, gotMethod)
	assert.Equal(t, "drain", status.Override)
}

func TestMaintenanceClient_StatusError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "not found", http.StatusNotFound)
	}))
	defer srv.Close()

	_, err := NewMaintenanceClient(srv.URL, "token").Get(context.Background())

	var statusErr *StatusError
	require.True(t, errors.As(err, &statusErr))
	assert.Equal(t, http.StatusNotFound, statusErr.StatusCode)
}
