package server

import (
	"OpenLinkHub/src/dashboard"
	"OpenLinkHub/src/hardware"
	"OpenLinkHub/src/templates"
	"bytes"
	"encoding/json"
	"html/template"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHardwareAPI(t *testing.T) {
	zero := 0.0
	fixture := hardware.Snapshot{
		CPUs: []hardware.CPU{{PackageID: 0}, {PackageID: 1}},
		GPUs: []hardware.GPU{
			{PCIAddress: "0000:01:00.0", Driver: "amdgpu", CoreCelsius: &zero},
			{PCIAddress: "0000:02:00.0", Driver: "amdgpu"},
			{PCIAddress: "0000:03:00.0", Driver: "nouveau"},
		},
		Storage: []hardware.Storage{{ID: "disk1", Driver: "nvme"}, {ID: "disk2", Driver: "drivetemp"}},
	}
	routes := setRoutes(func() hardware.Snapshot { return fixture })
	res := httptest.NewRecorder()
	routes.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/api/hardware", nil))
	var response struct {
		Code   int `json:"code"`
		Status int `json:"status"`
		Data   hardware.Snapshot
	}
	if err := json.Unmarshal(res.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if res.Code != http.StatusOK || response.Code != http.StatusOK || response.Status != 1 ||
		len(response.Data.CPUs) != 2 || len(response.Data.GPUs) != 3 || len(response.Data.Storage) != 2 {
		t.Fatalf("unexpected API response: %s", res.Body.String())
	}
	if res.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("snapshot must not be cached by the browser")
	}
	if response.Data.GPUs[0].CoreCelsius == nil || *response.Data.GPUs[0].CoreCelsius != 0 ||
		response.Data.GPUs[1].CoreCelsius != nil || strings.Contains(res.Body.String(), "hotspotCelsius") {
		t.Fatalf("zero and unsupported values must remain distinct: %s", res.Body.String())
	}

	res = httptest.NewRecorder()
	routes.ServeHTTP(res, httptest.NewRequest(http.MethodPost, "/api/hardware", nil))
	if res.Code != http.StatusMethodNotAllowed {
		t.Fatalf("want 405, got %d", res.Code)
	}
}

func TestLegacyTemperatureRoutesRemainRegistered(t *testing.T) {
	routes := setRoutes(hardware.Current).(*http.ServeMux)
	for _, path := range []string{
		"/api/cpuTemp", "/api/cpuTemp/clean", "/api/cpuLoad",
		"/api/gpuTemp", "/api/gpuTemp/clean", "/api/gpuTemps", "/api/gpuLoad",
		"/api/storageTemp", "/api/temperatures/", "/api/temperatures/graph/",
	} {
		if _, pattern := routes.Handler(httptest.NewRequest(http.MethodGet, path, nil)); pattern != path {
			t.Errorf("%s matched %q", path, pattern)
		}
	}
}

func TestHardwareVisibilityTemplate(t *testing.T) {
	tpl := template.Must(template.ParseFiles("../../web/temperature-bar.html"))
	for _, test := range []struct {
		name      string
		dashboard dashboard.Dashboard
		page      string
		visible   []string
	}{
		{"all", dashboard.Dashboard{ShowCpu: true, ShowGpu: true, ShowDisk: true, ShowRam: true, Celsius: true}, "index",
			[]string{"data-cpu", "data-gpu", "data-storage", "data-ram", `data-celsius="true"`, `data-compact="false"`}},
		{"only GPU", dashboard.Dashboard{ShowGpu: true}, "index", []string{"data-gpu", `data-celsius="false"`, `data-compact="false"`}},
		{"disk overview", dashboard.Dashboard{ShowDisk: true, ShowRam: true}, "temperature", []string{"data-storage", `data-celsius="false"`, `data-compact="true"`}},
		{"none", dashboard.Dashboard{}, "index", nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			var output bytes.Buffer
			if err := tpl.ExecuteTemplate(&output, "temperature-bar", templates.Web{Dashboard: test.dashboard, Page: test.page}); err != nil {
				t.Fatal(err)
			}
			html := strings.TrimSpace(output.String())
			for _, attr := range test.visible {
				if !strings.Contains(html, attr) {
					t.Errorf("missing %s in %q", attr, html)
				}
			}
			if strings.Count(html, "data-") != len(test.visible) || (len(test.visible) == 0 && html != "") {
				t.Fatalf("unexpected category visibility: %q", html)
			}
		})
	}
}
