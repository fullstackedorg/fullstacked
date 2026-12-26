package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// The agent server (docs/architecture.md#the-agent-server): this computer's
// harnesses and threads for the terminals and apps that connect to it, over
// one WebSocket each (see connection.go). It has no login: it listens on this
// computer only unless told otherwise, and a plugin (Authorize) secures it.

// ServerPort is the first port tried, as for the dev server
const ServerPort = 9000

// how many ports are tried from the first one
const serverPorts = 100

type ServeOptions struct {
	// the agent's projects folder; the settings' one, else the caller's root
	Folder string `json:"folder"`
	// the settings' name by default
	Name string `json:"name"`
	// an address of this computer to listen on; this computer only by default
	Host string `json:"host"`
	// the first port tried, ServerPort by default
	Port int `json:"port"`
	// a plugin decides who connects
	Plugin bool `json:"plugin"`
	// the plugin has something to add to a prompt
	Notes bool `json:"notes"`
	// a folder with the CLI's own `fullstacked`: the harnesses find it first
	Path string `json:"path"`
	// what the harnesses are told about the host, after Briefing
	Briefing string `json:"briefing"`
	// servers of tools given to the harnesses
	McpServers []McpServer `json:"mcpServers"`
}

// ServerInfo is what the server answers to GET /: enough to tell it is an
// agent server, and which
type ServerInfo struct {
	// "agent"
	Fullstacked string `json:"fullstacked"`
	Protocol    int    `json:"protocol"`
	// the same after a restart, from its folder
	Id   string `json:"id"`
	Name string `json:"name"`
}

// Protocol is the version of the messages (connection.go), raised when a
// client of the previous one can't use the new one
const Protocol = 1

// ConnectionRequest is what a plugin decides from
type ConnectionRequest struct {
	Id int `json:"id"`
	// the client's address, without its port
	Address string `json:"address"`
	// its path and query, as asked
	Url string `json:"url"`
	// lower case names
	Headers map[string]string `json:"headers"`
}

// NoteRequest asks a plugin what the harness should know before a prompt
type NoteRequest struct {
	Id int `json:"id"`
	// the thread's id
	Thread string `json:"thread"`
	// its project folder, "" for the agent's folder itself
	Project string `json:"project"`
}

// Scope is what a connection may reach. A nil list allows everything.
type Scope struct {
	// project folders, "" for the agent's folder itself
	Projects  []string `json:"projects"`
	Harnesses []string `json:"harnesses"`
	// thread ids
	Threads []string `json:"threads"`
	// a program's name for itself, such as "app": the threads it starts carry
	// it (ThreadInfo.Source), and it reaches those only. "": every thread, as
	// the user's own clients
	Source string `json:"source"`
}

// Authorization is a plugin's answer to a ConnectionRequest
type Authorization struct {
	Allowed bool `json:"allowed"`
	// who connects, for the server's log
	Identity string `json:"identity"`
	Scope    Scope  `json:"scope"`
}

type Server struct {
	Info   ServerInfo
	Folder string
	// how this computer reaches it
	Url  string
	Port int

	// who may connect, everyone when nil
	authorize func(context.Context, ConnectionRequest) (Authorization, error)
	// what a harness is told ahead of a prompt, nothing when nil
	note func(context.Context, NoteRequest) (string, error)
	log  func(string)

	threads *threads
	http    *http.Server
	ctx     context.Context
	cancel  context.CancelFunc
	open    sync.WaitGroup
	closing sync.Once

	mutex       sync.Mutex
	nextRequest int
}

// StartServer listens and serves until Close
func StartServer(
	options ServeOptions,
	authorize func(context.Context, ConnectionRequest) (Authorization, error),
	note func(context.Context, NoteRequest) (string, error),
	log func(string),
) (*Server, error) {
	folder, err := filepath.Abs(options.Folder)
	if err != nil {
		return nil, err
	}
	if info, err := os.Stat(folder); err != nil || !info.IsDir() {
		return nil, fmt.Errorf("%s is not a folder", folder)
	}
	if real, err := filepath.EvalSymlinks(folder); err == nil {
		folder = real
	}
	base := options.Port
	if base == 0 {
		base = ServerPort
	}
	id := folderId(folder)
	if url, ok := findServer(id, base); ok {
		return nil, fmt.Errorf("the agent of %s already runs at %s", folder, url)
	}

	threads, err := openThreads(folder, options)
	if err != nil {
		return nil, err
	}
	listeners, port, err := listen(options.Host, base)
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithCancel(context.Background())
	s := &Server{
		Info:      ServerInfo{Fullstacked: "agent", Protocol: Protocol, Id: id, Name: options.Name},
		Folder:    folder,
		Port:      port,
		Url:       "http://" + net.JoinHostPort(reachableHost(options.Host), strconv.Itoa(port)),
		authorize: authorize,
		note:      note,
		log:       log,
		threads:   threads,
		ctx:       ctx,
		cancel:    cancel,
	}
	if s.log == nil {
		s.log = func(string) {}
	}
	s.http = &http.Server{Handler: s, ReadHeaderTimeout: 10 * time.Second}
	for _, l := range listeners {
		go s.http.Serve(l)
	}
	return s, nil
}

// Close ends the connections and every harness; the threads can be resumed
// by the next server of the folder
func (s *Server) Close() {
	s.closing.Do(func() {
		s.cancel()
		s.http.Close()
		s.threads.close()
		s.open.Wait()
	})
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Only web pages send an Origin. Any page open in a browser of this
	// computer could otherwise drive its agents through localhost.
	if r.Header.Get("Origin") != "" {
		http.Error(w, "web pages can't connect to an agent", http.StatusForbidden)
		return
	}
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		if r.URL.Path != "/" || r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(s.Info)
		return
	}

	s.open.Add(1)
	defer s.open.Done()

	address, _, _ := net.SplitHostPort(r.RemoteAddr)
	who := address
	scope := Scope{}
	if s.authorize != nil {
		authorization, err := s.ask(r, address)
		if err != nil || !authorization.Allowed {
			s.log(address + " refused")
			http.Error(w, "refused", http.StatusForbidden)
			return
		}
		if authorization.Identity != "" {
			who = authorization.Identity + " (" + address + ")"
		}
		scope = authorization.Scope
	}

	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	s.log(who + " connected")
	newConnection(s, ws, scope).run()
	s.log(who + " disconnected")
}

// how long a plugin has to decide (a sign-in service to ask)
const authorizeTimeout = 30 * time.Second

func (s *Server) requestId() int {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.nextRequest++
	return s.nextRequest
}

func (s *Server) ask(r *http.Request, address string) (Authorization, error) {
	headers := map[string]string{}
	for name, values := range r.Header {
		headers[strings.ToLower(name)] = strings.Join(values, ", ")
	}
	ctx, cancel := context.WithTimeout(s.ctx, authorizeTimeout)
	defer cancel()
	return s.authorize(ctx, ConnectionRequest{
		Id:      s.requestId(),
		Address: address,
		Url:     r.URL.RequestURI(),
		Headers: headers,
	})
}

// the prompt waits for the note
const noteTimeout = 5 * time.Second

// noteFor is the plugin's note ahead of a prompt in t. The prompt goes
// without one when the plugin fails.
func (s *Server) noteFor(t ThreadInfo) string {
	if s.note == nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(s.ctx, noteTimeout)
	defer cancel()
	note, err := s.note(ctx, NoteRequest{Id: s.requestId(), Thread: t.Id, Project: t.Project})
	if err != nil {
		s.log("no note for a prompt: " + err.Error())
	}
	return note
}

func (s Scope) harness(id string) bool {
	return s.Harnesses == nil || slices.Contains(s.Harnesses, id)
}

func (s Scope) project(project string) bool {
	return s.Projects == nil || slices.Contains(s.Projects, project)
}

func (s Scope) thread(t ThreadInfo) bool {
	return s.harness(t.Harness) && s.project(t.Project) &&
		(s.Threads == nil || slices.Contains(s.Threads, t.Id)) &&
		(s.Source == "" || s.Source == t.Source)
}

// listen takes the first free port from base up. Without a host, it listens
// on this computer only, on both of localhost's addresses.
func listen(host string, base int) ([]net.Listener, int, error) {
	hosts := []string{host}
	if host == "" {
		hosts = []string{"127.0.0.1", "::1"}
	}
	var failure error
	for port := base; port < base+serverPorts && port <= 65535; port++ {
		// a server on every address leaves localhost's free to listen on,
		// and would answer for it
		if answers(port) {
			failure = fmt.Errorf("port %d is taken", port)
			continue
		}
		listeners := []net.Listener{}
		for i, h := range hosts {
			l, err := net.Listen("tcp", net.JoinHostPort(h, strconv.Itoa(port)))
			if err == nil {
				listeners = append(listeners, l)
			} else if i == 0 {
				failure = err
				break
			}
			// a computer without IPv6 has no ::1
		}
		if len(listeners) > 0 {
			return listeners, port, nil
		}
	}
	return nil, 0, fmt.Errorf("no free port from %d: %w", base, failure)
}

func answers(port int) bool {
	for _, host := range []string{"127.0.0.1", "::1"} {
		c, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), 200*time.Millisecond)
		if err == nil {
			c.Close()
			return true
		}
	}
	return false
}

// reachableHost is a host this computer reaches a server listening on host by
func reachableHost(host string) string {
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		return "localhost"
	}
	return host
}

// Addresses are the URLs other computers reach the server by, when it
// listens on every address
func (s *Server) Addresses(host string) []string {
	urls := []string{}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsUnspecified() || inContainer() {
		return urls
	}
	addresses, _ := net.InterfaceAddrs()
	for _, address := range addresses {
		n, ok := address.(*net.IPNet)
		if ok && n.IP.To4() != nil && !n.IP.IsLoopback() && !n.IP.IsLinkLocalUnicast() {
			urls = append(urls, "http://"+net.JoinHostPort(n.IP.String(), strconv.Itoa(s.Port)))
		}
	}
	return urls
}

// inContainer: its addresses are its own network's, other computers reach the
// port it publishes
func inContainer() bool {
	for _, file := range []string{"/.dockerenv", "/run/.containerenv"} {
		if _, err := os.Stat(file); err == nil {
			return true
		}
	}
	return false
}

// how many ports a client looks at from ServerPort for this computer's agent
const discoveredPorts = 20

var discovery = &http.Client{
	Timeout: 2 * time.Second,
	// this computer only: never through a proxy
	Transport: &http.Transport{DisableKeepAlives: true},
}

// FoundServer is an agent server of this computer
type FoundServer struct {
	ServerInfo `tstype:",extends"`
	Url        string `json:"url"`
}

// FindServers lists the agent servers of this computer, by port
func FindServers(base int) []FoundServer {
	if base == 0 {
		base = ServerPort
	}
	found := make([]*FoundServer, discoveredPorts)
	var asked sync.WaitGroup
	for i := range found {
		asked.Go(func() {
			url := "http://localhost:" + strconv.Itoa(base+i)
			if info, err := readInfo(url); err == nil {
				found[i] = &FoundServer{ServerInfo: info, Url: url}
			}
		})
	}
	asked.Wait()
	servers := []FoundServer{}
	for _, f := range found {
		if f != nil {
			servers = append(servers, *f)
		}
	}
	return servers
}

func findServer(id string, base int) (string, bool) {
	for _, s := range FindServers(base) {
		if s.Id == id {
			return s.Url, true
		}
	}
	return "", false
}

func readInfo(url string) (ServerInfo, error) {
	var info ServerInfo
	response, err := discovery.Get(url)
	if err != nil {
		return info, err
	}
	defer response.Body.Close()
	err = json.NewDecoder(http.MaxBytesReader(nil, response.Body, 4096)).Decode(&info)
	if err == nil && info.Fullstacked != "agent" {
		err = errors.New("not an agent server")
	}
	return info, err
}

// AgentInfo is the agent as a connected client sees it
type AgentInfo struct {
	ServerInfo `tstype:",extends"`
	// macOS, Linux or Windows, as Go names them
	Platform string `json:"platform"`
	// the harness a new thread takes when none is named
	Harness string `json:"harness"`
	// the largest file a prompt takes, in bytes; an older agent takes none
	MaxFile int64 `json:"maxFile"`
	// it knows Scope.Source; an older agent would show a program every thread
	Sources bool `json:"sources"`
}

func (s *Server) agent() AgentInfo {
	settings, _ := ReadSettings()
	return AgentInfo{ServerInfo: s.Info, Platform: runtime.GOOS, Harness: settings.Harness, MaxFile: MaxFile, Sources: true}
}
