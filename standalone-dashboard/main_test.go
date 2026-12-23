package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestReadOnlyRoutes(t *testing.T) {
	var cooling atomic.Pointer[coolingCache]
	handler, err := newHandler(&cooling, "http://openlinkhub.example:27003")
	if err != nil {
		t.Fatal(err)
	}
	for _, request := range []struct {
		method, path string
		want         int
	}{
		{"GET", "/", 200},
		{"GET", "/api/hardware", 200},
		{"GET", "/api/cooling", 200},
		{"GET", "/static/js/temperature-bar.js", 200},
		{"POST", "/", 405},
		{"POST", "/api/cooling", 405},
		{"PUT", "/api/hardware", 405},
		{"POST", "/api/speed", 404},
		{"GET", "/api/backup", 404},
		{"GET", "/device/control", 404},
	} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(request.method, request.path, nil))
		if w.Code != request.want {
			t.Errorf("%s %s: got %d, want %d", request.method, request.path, w.Code, request.want)
		}
		if request.method == "GET" && request.path == "/" &&
			!strings.Contains(w.Body.String(), "http://openlinkhub.example:27003/temperature") {
			t.Error("dashboard did not link to the configured OpenLinkHub service")
		}
	}
}

func TestCoolingUsesLegacyReadOnlyInventory(t *testing.T) {
	ppa := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/devices/" {
			t.Error("unexpected PPA request", r.Method, r.URL.Path)
			http.Error(w, "unexpected", 400)
			return
		}
		fmt.Fprint(w, `{"devices":{"one":{"Product":"COMMANDER DUO","GetDevice":{"devices":{
			"1":{"channelId":1,"name":"Fan 2","rpm":1113,"profile":"MI50Cooling","HasSpeed":true},
			"0":{"channelId":0,"name":"Fan 1","rpm":1102,"profile":"MI50Cooling","HasSpeed":true},
			"2":{"channelId":2,"name":"Temperature probe","HasSpeed":false}
		}}}}}`)
	}))
	defer ppa.Close()
	have, err := readCooling(context.Background(), ppa.Client(), ppa.URL+"/api/devices/")
	if err != nil {
		t.Fatal(err)
	}
	if len(have) != 1 || have[0].Serial != "one" || len(have[0].Channels) != 2 {
		t.Fatalf("unexpected inventory: %+v", have)
	}
	for i, fan := range have[0].Channels {
		if fan.RPM == nil || *fan.RPM < 1000 || fan.ChannelID != i || !strings.EqualFold(fan.Profile, "MI50Cooling") {
			t.Fatalf("unexpected fan: %+v", fan)
		}
	}
}

func TestPPAOriginExcludesCredentialsAndNonOriginURLs(t *testing.T) {
	if got, err := ppaOrigin("http://openlinkhub.example:27003/"); err != nil ||
		got != "http://openlinkhub.example:27003" {
		t.Fatalf("valid origin: got %q, err %v", got, err)
	}
	for _, invalid := range []string{
		"file:///tmp/openlinkhub", "http://user:example@openlinkhub.example",
		"http://openlinkhub.example/settings", "http://openlinkhub.example/?foo=bar",
	} {
		if _, err := ppaOrigin(invalid); err == nil {
			t.Errorf("accepted an invalid origin: %s", invalid)
		}
	}
}
