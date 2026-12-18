package main

import (
	"context"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

//go:embed static/*
var assets embed.FS

type Request struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Song    string `json:"song"`
	Artist  string `json:"artist"`
	Created string `json:"created"`
	Status  string `json:"status"`
}
type Store struct {
	Next     int64     `json:"next"`
	Requests []Request `json:"requests"`
}

var mu sync.Mutex
var store = Store{Next: 1, Requests: []Request{}}
var dataFile string
var password string

func save(s Store) error {
	b, e := json.MarshalIndent(s, "", "  ")
	if e != nil {
		return e
	}
	tmp := dataFile + ".tmp"
	if e = os.WriteFile(tmp, b, 0600); e != nil {
		return e
	}
	return os.Rename(tmp, dataFile)
}
func reply(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}
func fail(w http.ResponseWriter, code int, msg string) {
	reply(w, code, map[string]string{"error": msg})
}
func local(r *http.Request) bool {
	u, p, ok := r.BasicAuth()
	return ok && u == "dj" && subtle.ConstantTimeCompare([]byte(p), []byte(password)) == 1
}
func admin(w http.ResponseWriter, r *http.Request) bool {
	if !local(r) {
		w.Header().Set("WWW-Authenticate", `Basic realm="DJ Requests", charset="UTF-8"`)
		fail(w, 401, "Connexion DJ requise.")
		return false
	}
	return true
}
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		fail(w, 415, "Format invalide.")
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	d := json.NewDecoder(r.Body)
	if d.Decode(v) != nil {
		fail(w, 400, "Données invalides.")
		return false
	}
	var extra any
	if d.Decode(&extra) != io.EOF {
		fail(w, 400, "Données invalides.")
		return false
	}
	return true
}
func valid(s string, max int) bool { return utf8.RuneCountInString(s) <= max }
func apiRequests(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case "GET":
		if !admin(w, r) {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		reply(w, 200, store.Requests)
	case "POST":
		var x Request
		if !decode(w, r, &x) {
			return
		}
		x.Name = strings.TrimSpace(x.Name)
		x.Song = strings.TrimSpace(x.Song)
		x.Artist = strings.TrimSpace(x.Artist)
		if x.Name == "" || x.Song == "" || !valid(x.Name, 60) || !valid(x.Song, 120) || !valid(x.Artist, 100) {
			fail(w, 400, "Entre un nom et un titre valides.")
			return
		}
		mu.Lock()
		defer mu.Unlock()
		if len(store.Requests) >= 10000 {
			fail(w, 503, "Liste pleine : demande au DJ.")
			return
		}
		x.ID = store.Next
		x.Created = time.Now().Format(time.RFC3339Nano)
		x.Status = "pending"
		s := Store{Next: store.Next + 1, Requests: append(append([]Request{}, store.Requests...), x)}
		if e := save(s); e != nil {
			log.Print(e)
			fail(w, 500, "Impossible d’enregistrer la demande.")
			return
		}
		store = s
		reply(w, 201, map[string]bool{"ok": true})
	default:
		fail(w, 405, "Méthode invalide.")
	}
}
func action(w http.ResponseWriter, r *http.Request) {
	if !admin(w, r) {
		return
	}
	if r.Method != "POST" || r.Header.Get("X-DJ-Action") != "1" {
		fail(w, 405, "Action invalide.")
		return
	}
	var x struct {
		ID     int64  `json:"id"`
		Action string `json:"action"`
	}
	if !decode(w, r, &x) {
		return
	}
	mu.Lock()
	defer mu.Unlock()
	s := Store{Next: store.Next, Requests: append([]Request{}, store.Requests...)}
	if x.Action == "clear" {
		s.Requests = []Request{}
	} else {
		found := false
		for i, v := range s.Requests {
			if v.ID != x.ID {
				continue
			}
			found = true
			switch x.Action {
			case "played":
				s.Requests[i].Status = "played"
			case "pending":
				s.Requests[i].Status = "pending"
			case "delete":
				s.Requests = append(s.Requests[:i], s.Requests[i+1:]...)
			default:
				fail(w, 400, "Action inconnue.")
				return
			}
			break
		}
		if !found {
			fail(w, 404, "Demande introuvable.")
			return
		}
	}
	if e := save(s); e != nil {
		log.Print(e)
		fail(w, 500, "Échec de l’enregistrement.")
		return
	}
	store = s
	reply(w, 200, map[string]bool{"ok": true})
}
func info(w http.ResponseWriter, r *http.Request) {
	if !admin(w, r) {
		return
	}
	reply(w, 200, map[string]string{"url": os.Getenv("RENDER_EXTERNAL_URL"), "status": "Adresse permanente de ton service web."})
}
func page(name, typ string, onlyLocal bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if onlyLocal && !admin(w, r) {
			return
		}
		b, e := assets.ReadFile("static/" + name)
		if e != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", typ)
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Write(b)
	}
}
func main() {
	password = os.Getenv("DJ_PASSWORD")
	if len(password) < 12 {
		log.Fatal("DJ_PASSWORD doit contenir au moins 12 caractères")
	}
	dir := os.Getenv("DATA_DIR")
	if dir == "" {
		dir = "./data"
	}
	if e := os.MkdirAll(dir, 0700); e != nil {
		log.Fatal(e)
	}
	dataFile = filepath.Join(dir, "requests.json")
	if b, e := os.ReadFile(dataFile); e == nil {
		if e = json.Unmarshal(b, &store); e != nil {
			log.Fatalf("Fichier de demandes illisible : %v", e)
		}
		if store.Requests == nil {
			store.Requests = []Request{}
		}
		if store.Next < 1 {
			store.Next = 1
		}
	} else if !os.IsNotExist(e) {
		log.Fatal(e)
	}
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	ln, e := net.Listen("tcp", ":"+port)
	if e != nil {
		log.Fatal(e)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		page("guest.html", "text/html; charset=utf-8", false)(w, r)
	})
	mux.HandleFunc("/dj", page("dj.html", "text/html; charset=utf-8", true))
	mux.HandleFunc("/style.css", page("style.css", "text/css; charset=utf-8", false))
	mux.HandleFunc("/guest.js", page("guest.js", "text/javascript; charset=utf-8", false))
	mux.HandleFunc("/dj.js", page("dj.js", "text/javascript; charset=utf-8", true))
	mux.HandleFunc("/qr.js", page("qr.js", "text/javascript; charset=utf-8", true))
	mux.HandleFunc("/api/requests", apiRequests)
	mux.HandleFunc("/api/action", action)
	mux.HandleFunc("/api/info", info)
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) })
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 30 * time.Second}
	go func() { <-ctx.Done(); srv.Close() }()
	log.Print("DJ Requests prêt sur port ", port)
	if e = srv.Serve(ln); e != nil && e != http.ErrServerClosed {
		log.Fatal(e)
	}
}
