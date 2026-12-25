package client

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestNewDirectAPIClientStreamsNotificationsWithSSEClient(t *testing.T) {
	firstReceived := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		fmt.Fprint(w, "data: {\"log\":\"first\"}\n\n")
		flusher.Flush()
		select {
		case <-firstReceived:
		case <-r.Context().Done():
			return
		}
		fmt.Fprint(w, "data: {\"log\":\"second\"}\n\n")
		flusher.Flush()
	}))
	defer server.Close()
	// Close blocks until the handler returns, and the handler can wait for a reader that failed.
	defer server.CloseClientConnections()

	// The regular client has a timeout that cuts a long stream, so it must not get the request
	httpClient := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("the stream uses the regular client")
	})}
	sseClient := &http.Client{}
	client := NewDirectAPIClient(httpClient, sseClient, server.URL, "")

	notifications, err := client.GetTestWorkflowExecutionNotifications("execution-id")
	require.NoError(t, err)

	var received []testkube.TestWorkflowExecutionNotification
	timeout := time.After(5 * time.Second)
	for done := false; !done; {
		select {
		case n, ok := <-notifications:
			if !ok {
				done = true
				break
			}
			received = append(received, n)
			if len(received) == 1 {
				close(firstReceived)
			}
		case <-timeout:
			t.Fatal("notification stream did not finish")
		}
	}

	require.Len(t, received, 2)
	assert.Equal(t, "second", received[1].Log)
}
