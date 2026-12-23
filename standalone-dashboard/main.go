// The standalone dashboard serves the telemetry cards independently of the
// OpenLinkHub service. It has no controller driver or device write path.
package main

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"html/template"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"sort"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/garanews/OpenLinkHub/standalone-dashboard/internal/hardware"
)

//go:embed assets/web/*.html assets/static
var assets embed.FS

type fan struct {
	ChannelID int    `json:"channelId"`
	Name      string `json:"name"`
	RPM       *int   `json:"rpm,omitempty"`
	Profile   string `json:"profile"`
	HasSpeed  bool   `json:"HasSpeed"`
}

type controller struct {
	Product  string `json:"product"`
	Serial   string `json:"serial,omitempty"`
	Channels []fan  `json:"channels"`
}

type coolingCache struct {
	controllers []controller
}

type page struct {
	Page      string
	PPAURL    string
	Dashboard struct{ Celsius, ShowCpu, ShowGpu, ShowDisk, ShowRam bool }
}

func (page) Lang(key string) string {
	switch key {
	case "txtCpuTemperature":
		return "CPU temperature"
	case "txtGpuTemperature":
		return "GPU temperature"
	case "txtStorageTemperature":
		return "Storage temperature"
	case "txtMemory":
		return "Memory"
	}
	return key
}

// ppaOrigin accepts the origin of the existing OpenLinkHub service. The
// address is also linked from the dashboard, so it must be browser-reachable.
func ppaOrigin(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" ||
		u.ForceQuery || u.Fragment != "" {
		return "", errors.New("OpenLinkHub URL must be an HTTP(S) origin without credentials, path, query or fragment")
	}
	return u.Scheme + "://" + u.Host, nil
}

func readCooling(ctx context.Context, client *http.Client, url string) ([]controller, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	response, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("PPA devices HTTP %d", response.StatusCode)
	}

	var body struct {
		Devices map[string]struct {
			Product   string
			Serial    string
			GetDevice struct{ Devices map[string]fan }
		}
	}
	const maxBody = 256 << 10
	content, err := io.ReadAll(io.LimitReader(response.Body, maxBody+1))
	if err != nil {
		return nil, err
	}
	if len(content) > maxBody {
		return nil, errors.New("PPA devices response too large")
	}
	if err := json.Unmarshal(content, &body); err != nil {
		return nil, err
	}

	controllers := []controller{}
	for key, device := range body.Devices {
		if device.Product != "COMMANDER DUO" {
			continue
		}
		channels := []fan{}
		for _, channel := range device.GetDevice.Devices {
			if channel.HasSpeed {
				channels = append(channels, channel)
			}
		}
		sort.Slice(channels, func(i, j int) bool { return channels[i].ChannelID < channels[j].ChannelID })
		serial := device.Serial
		if serial == "" {
			serial = key
		}
		controllers = append(controllers, controller{Product: device.Product, Serial: serial, Channels: channels})
	}
	return controllers, nil
}

func pollCooling(ctx context.Context, cache *atomic.Pointer[coolingCache], devicesURL string) {
	transport := &http.Transport{}
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Transport: transport,
		Timeout:   1200 * time.Millisecond,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		snapshot, err := readCooling(ctx, client, devicesURL)
		if err != nil {
			snapshot = []controller{}
		}
		cache.Store(&coolingCache{controllers: snapshot})
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func serveData(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if err := json.NewEncoder(w).Encode(struct {
		Status int `json:"status"`
		Data   any `json:"data"`
	}{Status: 1, Data: value}); err != nil {
		log.Print(err)
	}
}

func newHandler(cooling *atomic.Pointer[coolingCache], ppaURL string) (http.Handler, error) {
	tpl, err := template.ParseFS(assets, "assets/web/index.html", "assets/web/temperature-bar.html")
	if err != nil {
		return nil, err
	}
	view := page{Page: "index", PPAURL: ppaURL}
	view.Dashboard.Celsius = true
	view.Dashboard.ShowCpu = true
	view.Dashboard.ShowGpu = true
	view.Dashboard.ShowDisk = true
	view.Dashboard.ShowRam = true
	var content bytes.Buffer
	if err := tpl.ExecuteTemplate(&content, "index.html", view); err != nil {
		return nil, err
	}

	return routes(content.Bytes(), cooling), nil
}

func routes(index []byte, cooling *atomic.Pointer[coolingCache]) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; frame-ancestors 'none'")
		http.ServeContent(w, r, "index.html", time.Time{}, bytes.NewReader(index))
	})
	for _, path := range []string{
		"/static/css/bootstrap.min.css", "/static/css/themes/default.css", "/static/css/readonly.css",
		"/static/js/jquery-3.7.1.min.js", "/static/js/temperature-bar.js",
	} {
		mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
			http.ServeFileFS(w, r, assets, "assets"+path)
		})
	}
	mux.HandleFunc("GET /api/hardware", func(w http.ResponseWriter, _ *http.Request) {
		serveData(w, hardware.Current())
	})
	mux.HandleFunc("GET /api/cooling", func(w http.ResponseWriter, _ *http.Request) {
		if current := cooling.Load(); current != nil {
			serveData(w, current.controllers)
			return
		}
		serveData(w, []controller{})
	})
	return mux
}

func main() {
	listen := flag.String("listen", "127.0.0.1:27004", "dashboard listen address")
	ppa := flag.String("ppa-url", "http://127.0.0.1:27003", "origin of the existing OpenLinkHub service")
	flag.Parse()
	origin, err := ppaOrigin(*ppa)
	if err != nil {
		log.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var cooling atomic.Pointer[coolingCache]
	handler, err := newHandler(&cooling, origin)
	if err != nil {
		log.Fatal(err)
	}
	go hardware.Run(ctx, hardware.Options{})
	go pollCooling(ctx, &cooling, origin+"/api/devices/")
	server := &http.Server{
		Addr: *listen, Handler: handler,
		ReadHeaderTimeout: 3 * time.Second, WriteTimeout: 8 * time.Second,
		IdleTimeout: 30 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdown)
	}()
	log.Printf("OpenLinkHub dashboard on http://%s", *listen)
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
