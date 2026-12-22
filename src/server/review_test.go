package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestUnauthenticatedLANIsReadOnly(t *testing.T) {
	handler := localWrites(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	for _, test := range []struct {
		name, method, path, peer, host, origin string
		want                                   int
	}{
		{"LAN dashboard", "GET", "/api/hardware", "192.0.2.2:40000", "192.0.2.1:27003", "", 204},
		{"LAN profile creation", "POST", "/api/temperatures/new", "192.0.2.2:40000", "192.0.2.1:27003", "", 403},
		{"LAN PWM settings", "PUT", "/api/temperatures/externalSettings", "192.0.2.2:40000", "192.0.2.1:27003", "", 403},
		{"LAN backup", "GET", "/api/backup", "192.0.2.2:40000", "192.0.2.1:27003", "", 403},
		{"LAN media control", "GET", "/api/media/play", "192.0.2.2:40000", "192.0.2.1:27003", "", 403},
		{"loopback CLI", "PUT", "/api/temperatures/externalSettings", "127.0.0.1:40000", "127.0.0.1:27003", "", 204},
		{"loopback UI", "PUT", "/api/temperatures/externalSettings", "[::1]:40000", "localhost:27003", "http://localhost:27003", 204},
		{"cross origin", "PUT", "/api/temperatures/externalSettings", "127.0.0.1:40000", "localhost:27003", "http://other.test", 403},
		{"nonlocal Host", "POST", "/api/temperatures/new", "127.0.0.1:40000", "other.test:27003", "", 403},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(test.method, "http://"+test.host+test.path, nil)
			request.RemoteAddr = test.peer
			if test.origin != "" {
				request.Header.Set("Origin", test.origin)
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != test.want {
				t.Fatalf("got %d, want %d", response.Code, test.want)
			}
		})
	}
}
