package api

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestNewHTTPServerTimeouts(t *testing.T) {
	srv := &Server{}
	hs := srv.newHTTPServer(context.Background(), http.NewServeMux(), "")

	assert.Equal(t, 10*time.Second, hs.ReadHeaderTimeout, "ReadHeaderTimeout padrao deve ser 10s")
	assert.Equal(t, 30*time.Second, hs.ReadTimeout, "ReadTimeout padrao deve ser 30s")
	assert.Equal(t, 2*time.Minute, hs.IdleTimeout)
	assert.Equal(t, 64<<10, hs.MaxHeaderBytes)
}
