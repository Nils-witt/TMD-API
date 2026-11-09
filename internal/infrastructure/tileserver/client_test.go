package tileserver_test

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/tileserver"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

const (
	token = "ts-token"
	mapID = "0196f3a0-0000-7000-8000-000000000001"
)

func newClient(t *testing.T, h http.HandlerFunc) *tileserver.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	c, err := tileserver.New(srv.URL, token)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestNew_RejectsInsecureURLs(t *testing.T) {
	t.Parallel()
	for _, u := range []string{"http://tiles.example.org", "ftp://tiles.example.org", "https://"} {
		if _, err := tileserver.New(u, token); err == nil {
			t.Errorf("New(%q) succeeded", u)
		}
	}
	if _, err := tileserver.New("https://tiles.example.org", ""); err == nil {
		t.Error("New without a token succeeded")
	}
}

func TestClient_ListSkipsMapsWithoutVersion(t *testing.T) {
	t.Parallel()
	c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/maps" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, `[{"uuid":"`+mapID+`","name":"Flood","description":"d","currentVersion":"3"},`+
			`{"uuid":"0196f3a0-0000-7000-8000-000000000002","name":"Empty","currentVersion":""}]`)
	})
	got, err := c.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := []domain.Overlay{{ID: mapID, Name: "Flood", Description: "d"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("List = %+v, want %+v", got, want)
	}
}

func TestClient_Bounds(t *testing.T) {
	t.Parallel()
	c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/maps/"+mapID+"/version/current/bounds" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, `{"minZoom":4,"maxZoom":18,"west":7,"south":50,"east":8,"north":51}`)
	})
	got, err := c.Bounds(t.Context(), mapID)
	if err != nil {
		t.Fatal(err)
	}
	want := domain.OverlayBounds{West: 7, South: 50, East: 8, North: 51, MinZoom: 4, MaxZoom: 18}
	if got != want {
		t.Errorf("Bounds = %+v, want %+v", got, want)
	}
}

func TestClient_Tile(t *testing.T) {
	t.Parallel()
	c := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path != "/maps/"+mapID+"/version/current/5/16/10.png":
			http.NotFound(w, r)
		case r.Header.Get("If-None-Match") == `"v1"`:
			w.Header().Set("ETag", `"v1"`)
			w.WriteHeader(http.StatusNotModified)
		default:
			w.Header().Set("Content-Type", "image/png")
			w.Header().Set("ETag", `"v1"`)
			_, _ = io.WriteString(w, "png")
		}
	})
	coord := domain.TileCoord{Z: 5, X: 16, Y: 10}

	tile, err := c.Tile(t.Context(), mapID, coord, usecase.TileConditions{})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(tile.Body)
	_ = tile.Body.Close()
	if string(body) != "png" || tile.ContentType != "image/png" || tile.ETag != `"v1"` {
		t.Errorf("Tile = %q %+v", body, tile)
	}

	tile, err = c.Tile(t.Context(), mapID, coord, usecase.TileConditions{IfNoneMatch: `"v1"`})
	if err != nil || !tile.NotModified {
		t.Errorf("conditional Tile = %+v, %v; want NotModified", tile, err)
	}

	if _, err := c.Tile(t.Context(), mapID, domain.TileCoord{Z: 5, X: 1, Y: 1}, usecase.TileConditions{}); !errors.Is(err, usecase.ErrOverlayNotFound) {
		t.Errorf("missing Tile error = %v, want ErrOverlayNotFound", err)
	}
}
