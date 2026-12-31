package govalin

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"slices"
	"time"

	"github.com/pkkummermo/govalin/internal/http/headers"
	"github.com/pkkummermo/govalin/internal/validation"
)

type (
	HandlerFunc       func(call *Call)
	BeforeFunc        func(call *Call) bool
	AfterFunc         func(call *Call)
	StaticHandlerFunc func(call *Call, staticConfig *StaticConfig)
)

type App struct {
	config          *Config
	createdTime     time.Time
	started         bool
	port            uint16
	mux             *http.ServeMux
	server          http.Server
	currentFragment string
	pathHandlers    []*pathHandler
	routes          routeIndex
	beforeHandlers  []*pathHandler
	afterHandlers   []*pathHandler
}

// New creates a new Govalin App instance.
func New(config ...ConfigFunc) *App {
	initConfig := newConfig()

	if len(config) > 0 {
		config[0](initConfig)
	}

	for _, plugin := range initConfig.server.plugins {
		slog.Debug(fmt.Sprintf("Plugins: Running OnInit for '%s'", plugin.Name()))
		plugin.OnInit(initConfig)
	}

	return &App{
		config:          initConfig,
		createdTime:     time.Now(),
		currentFragment: "",
		mux:             http.NewServeMux(),
	}
}

// Events allows you to subscribe to server events such as startup and
// shutdown on an already constructed App.
//
// This is the post-construction counterpart of Config.Events, for apps built
// elsewhere (e.g. by an application constructor or a test harness). Must be
// called before Start; late registrations are ignored with a warning, since
// Start reads the event lists without synchronization.
func (server *App) Events(eventFunc func(serverEvents *ServerEvents)) *App {
	if eventFunc == nil {
		return server
	}

	if server.started {
		slog.Warn("Events was called after Start; registration ignored. Register events before calling Start")
		return server
	}

	eventFunc(&server.config.server.events)
	return server
}

// Add a route to the given path
//
// Add a route which provides a scoped route function for which you can add
// methods or even more routes into. This allows for hierarchical building
// of routes and methods.
func (server *App) Route(path string, scopeFunc func()) *App {
	server.currentFragment += path

	scopeFunc()

	server.currentFragment = server.currentFragment[:len(server.currentFragment)-len(path)]

	return server
}

func (server *App) addMethod(method string, fullPath string, methodHandler HandlerFunc) {
	handler := server.getOrCreatePathHandlerByPath(fullPath)

	switch method {
	case http.MethodGet:
		if handler.Get != nil {
			slog.Error(fmt.Sprintf("GET already exists on path %s.", fullPath))
			os.Exit(1)
		}
		handler.Get = methodHandler
	case http.MethodPost:
		if handler.Post != nil {
			slog.Error(fmt.Sprintf("POST already exists on path %s.", fullPath))
			os.Exit(1)
		}
		handler.Post = methodHandler
	case http.MethodPut:
		if handler.Put != nil {
			slog.Error(fmt.Sprintf("PUT already exists on path %s.", fullPath))
			os.Exit(1)
		}
		handler.Put = methodHandler
	case http.MethodPatch:
		if handler.Patch != nil {
			slog.Error(fmt.Sprintf("PATCH already exists on path %s.", fullPath))
			os.Exit(1)
		}
		handler.Patch = methodHandler
	case http.MethodDelete:
		if handler.Delete != nil {
			slog.Error(fmt.Sprintf("DELETE already exists on path %s.", fullPath))
			os.Exit(1)
		}
		handler.Delete = methodHandler
	case http.MethodOptions:
		if handler.Options != nil {
			slog.Error(fmt.Sprintf("OPTIONS already exists on path %s.", fullPath))
			os.Exit(1)
		}
		handler.Options = methodHandler
	case http.MethodHead:
		if handler.Head != nil {
			slog.Error(fmt.Sprintf("HEAD already exists on path %s.", fullPath))
			os.Exit(1)
		}
		handler.Head = methodHandler
	default:
		slog.Warn(fmt.Sprintf("Unhandled method %s on path %s", method, fullPath))
		return
	}

	for _, onRouteAdded := range server.config.server.events.onRouteAdded {
		onRouteAdded(method, fullPath, methodHandler)
	}
}

// Add a before handler to given path
//
// Add a before handler that will run before any endpoint handler which matches
// the same request. If the before handler returns false, the request will be
// short circuited.
func (server *App) Before(path string, beforeFunc BeforeFunc) {
	fullPath := server.currentFragment + path

	if beforeFunc == nil {
		slog.Error(fmt.Sprintf("Before on path %s is nil.", fullPath))
		os.Exit(1)
	}

	handler := server.getOrCreatePathHandlerByPath(fullPath)

	if handler.Before != nil {
		slog.Error(fmt.Sprintf("Before already exists on path %s.", fullPath))
		os.Exit(1)
	}

	handler.Before = beforeFunc
	server.beforeHandlers = insertInRegistrationOrder(server.beforeHandlers, handler)
}

// Add an after handler to given path
//
// Add an after handler that will run after any endpoint handler which matches
// the same request.
func (server *App) After(path string, afterFunc AfterFunc) {
	fullPath := server.currentFragment + path

	if afterFunc == nil {
		slog.Error(fmt.Sprintf("After on path %s is nil.", fullPath))
		os.Exit(1)
	}

	handler := server.getOrCreatePathHandlerByPath(fullPath)

	if handler.After != nil {
		slog.Error(fmt.Sprintf("After already exists on path %s.", fullPath))
		os.Exit(1)
	}

	handler.After = afterFunc
	server.afterHandlers = insertInRegistrationOrder(server.afterHandlers, handler)
}

// Add a GET handler
//
// Add a GET handler based on where you are in a hierarchy composed from
// other method handlers or route handlers. It also answers HEAD requests for
// the path, unless a HEAD handler is registered for it.
func (server *App) Get(path string, handler HandlerFunc) *App {
	server.addMethod(http.MethodGet, server.currentFragment+path, handler)
	return server
}

// Add a POST handler
//
// Add a POST handler based on where you are in a hierarchy composed from
// other method handlers or route handlers.
func (server *App) Post(path string, handler HandlerFunc) *App {
	server.addMethod(http.MethodPost, server.currentFragment+path, handler)
	return server
}

// Add a PUT handler
//
// Add a PUT handler based on where you are in a hierarchy composed from
// other method handlers or route handlers.
func (server *App) Put(path string, handler HandlerFunc) *App {
	server.addMethod(http.MethodPut, server.currentFragment+path, handler)
	return server
}

// Add a PATCH handler
//
// Add a PATCH handler based on where you are in a hierarchy composed from
// other method handlers or route handlers.
func (server *App) Patch(path string, handler HandlerFunc) *App {
	server.addMethod(http.MethodPatch, server.currentFragment+path, handler)
	return server
}

// Add a DELETE handler
//
// Add a DELETE handler based on where you are in a hierarchy composed from
// other method handlers or route handlers.
func (server *App) Delete(path string, handler HandlerFunc) *App {
	server.addMethod(http.MethodDelete, server.currentFragment+path, handler)
	return server
}

// Add a OPTIONS handler
//
// Add a OPTIONS handler based on where you are in a hierarchy composed from
// other method handlers or route handlers.
func (server *App) Options(path string, handler HandlerFunc) *App {
	server.addMethod(http.MethodOptions, server.currentFragment+path, handler)
	return server
}

// Add a HEAD handler
//
// Add a HEAD handler based on where you are in a hierarchy composed from
// other method handlers or route handlers. It takes precedence over the GET
// handler that would otherwise answer the HEAD.
func (server *App) Head(path string, handler HandlerFunc) *App {
	server.addMethod(http.MethodHead, server.currentFragment+path, handler)
	return server
}

// Start the server
//
// Start the server based on given configuration.
func (server *App) Start(port ...uint16) error {
	if server.started {
		slog.Warn("Server is already started")
		return fmt.Errorf("server has already started")
	}
	server.started = true

	if len(port) > 0 {
		server.port = port[0]
	} else {
		server.port = server.config.server.port
	}

	listener, listenerErr := net.Listen("tcp", fmt.Sprintf(":%d", server.port))
	if listenerErr != nil {
		return listenerErr
	}

	// A configured port of 0 is assigned by the OS, and only listener.Addr() knows what it got.
	if tcpAddr, ok := listener.Addr().(*net.TCPAddr); ok {
		server.port = uint16(tcpAddr.Port)
	}

	for _, plugin := range server.config.server.plugins {
		slog.Debug(fmt.Sprintf("Plugins: Running Apply for '%s'", plugin.Name()))
		plugin.Apply(server)
	}

	server.mux.HandleFunc("/", server.rootHandlerFunc)

	server.server = http.Server{
		ReadHeaderTimeout: time.Second * time.Duration(server.config.server.maxReadTimeout),
		Handler:           server.mux,
	}

	if server.config.server.startupLogEnabled {
		slog.Info(fmt.Sprintf("Started govalin on port %d. Startup took %s 💪", server.port, time.Since(server.createdTime)))
		slog.Info(fmt.Sprintf("Server can be accessed at http://localhost:%d", server.port))
	}

	for _, onServerStartup := range server.config.server.events.onServerStartup {
		onServerStartup()
	}

	if serveErr := server.server.Serve(listener); serveErr != nil {
		if errors.Is(serveErr, http.ErrServerClosed) {
			return nil
		}
		return serveErr
	}

	return nil
}

// Port returns the port the server is bound to.
//
// After Start, this is the port the listener is actually bound to, read from
// the live listener — so when the server is started on port 0 (OS-assigned
// ephemeral port) this returns the real assigned port, not 0. Before Start is
// called it returns the zero value.
func (server *App) Port() uint16 {
	return server.port
}

// Shutdown the govalin server
//
// Start a graceful shutdown of the govalin instance.
func (server *App) Shutdown() error {
	if !server.started {
		slog.Warn("Server was not started")
		return nil
	}

	for _, onServerShutdown := range server.config.server.events.onServerShutdown {
		onServerShutdown()
	}

	if server.config.server.startupLogEnabled {
		slog.Info(fmt.Sprintf("Shutting down govalin. Server ran for %v 👋", time.Since(server.createdTime)))
	}

	ctx, closeFunc := context.WithTimeout(
		context.Background(),
		time.Duration(server.config.server.shutdownTimeoutInMS)*time.Millisecond,
	)
	defer closeFunc()

	return server.server.Shutdown(ctx)
}

func (server *App) getOrCreatePathHandlerByPath(path string) *pathHandler {
	if existingPathHandler := server.getPathHandlerByPath(path); existingPathHandler != nil {
		return existingPathHandler
	}

	newHandler, pathHandlerErr := newPathHandlerFromPathFragment(path)
	if pathHandlerErr != nil {
		slog.Error(fmt.Sprintf("Failed to create handler for path '%s'. Err: %v", path, pathHandlerErr))
		os.Exit(1)
	}

	newHandler.order = len(server.pathHandlers)
	server.pathHandlers = append(server.pathHandlers, newHandler)
	server.routes.add(newHandler)

	return newHandler
}

// insertInRegistrationOrder places a handler in a lifecycle list at the position
// its path holds in the route table, which is not where it was appended: Before
// and After can be registered on a path some earlier route already created.
func insertInRegistrationOrder(handlers []*pathHandler, handler *pathHandler) []*pathHandler {
	position := len(handlers)
	for position > 0 && handlers[position-1].order > handler.order {
		position--
	}

	return slices.Insert(handlers, position, handler)
}

func (server *App) getPathHandlerByPath(path string) *pathHandler {
	for _, pathHandler := range server.pathHandlers {
		if pathHandler.PathFragment == path {
			return pathHandler
		}
	}

	return nil
}

func (server *App) matchBeforeHandlers(call *Call) bool {
	for _, pathHandler := range server.beforeHandlers {
		if call.bypassLifecycle {
			return false
		}
		if pathHandler.PathMatcher.MatchesURL(call.URL().Path) {
			call.pathParams = pathHandler.PathMatcher.PathParams(call.URL().Path)

			if !pathHandler.Before(call) {
				return false
			}
		}
	}

	return true
}

func (server *App) matchHandlers(call *Call) {
	if server.callHandlerByMethod(call, call.Method()) {
		return
	}

	// HEAD is GET without a body (RFC 9110 §9.3.2), and net/http drops the body a GET handler
	// writes. A second pass, so a registered HEAD wins wherever it sits in the route table.
	if call.Method() == http.MethodHead {
		server.callHandlerByMethod(call, http.MethodGet)
	}
}

// callHandlerByMethod runs the first registered handler for the method whose
// path matches the request, and reports whether the request was handled.
func (server *App) callHandlerByMethod(call *Call, method string) bool {
	pathHandler := server.routes.match(call.URL().Path, method)
	if pathHandler == nil {
		return false
	}

	call.pathParams = pathHandler.PathMatcher.PathParams(call.URL().Path)
	pathHandler.GetHandlerByMethod(method)(call)

	return true
}

func (server *App) matchAfterHandlers(call *Call) {
	for _, pathHandler := range server.afterHandlers {
		if call.bypassLifecycle {
			return
		}
		if pathHandler.PathMatcher.MatchesURL(call.URL().Path) {
			call.pathParams = pathHandler.PathMatcher.PathParams(call.URL().Path)
			pathHandler.After(call)
		}
	}
}

var serverHeader = []string{"govalin"}

func (server *App) rootHandlerFunc(w http.ResponseWriter, req *http.Request) {
	incomingRequestTime := time.Now()
	w.Header()[headers.Server] = serverHeader

	call := newCallFromRequest(
		w,
		req,
		server.config,
		nil,
	)

	// Deferred so a bypassed or short-circuited request is logged like any other.
	if server.config.server.accessLogEnabled {
		defer func() {
			server.logAccessLog(call, float64(time.Since(incomingRequestTime))/float64(time.Millisecond))
		}()
	}

	// Registered after the access-log defer so LIFO flushes the status before it is logged.
	// bypassLifecycle is read when the defer runs; HTTPServe sets it later, inside the handler.
	defer func() {
		if !call.bypassLifecycle {
			call.sendStatusOrDefault()
		}
	}()

	if !server.matchBeforeHandlers(call) || call.bypassLifecycle {
		return
	}

	server.matchHandlers(call)
	if call.bypassLifecycle {
		return
	}

	server.matchAfterHandlers(call)
	if call.bypassLifecycle {
		return
	}

	// A handler that wrote without setting a status has handled it; a 404 body would corrupt it.
	if call.Status() == 0 && !call.committed() {
		server.notFoundHandler(call)
	}
}

func (server *App) logAccessLog(call *Call, durationInMS float64) {
	path := call.URL().Path
	if server.config.server.accessLogPath != nil {
		path = server.config.server.accessLogPath(path)
	}

	// The call ID is deliberately logged as sent, unlike the other request-controlled
	// values here — see ADR 0006.
	slog.Info(
		"incoming request",
		slog.String("id", call.ID()),
		slog.String("method", call.Method()),
		slog.Float64("duration_in_ms", durationInMS),
		slog.String("path", logSafeValue(path)),
		slog.Int("status", call.writtenStatus()),
		slog.String(
			"user_agent",
			logSafeValue(call.UserAgent()),
		),
	)
}

func (server *App) notFoundHandler(call *Call) {
	call.Status(http.StatusNotFound)
	call.JSON(validation.NewError(
		validation.NewErrorResponse(
			http.StatusNotFound,
			validation.NewParameterErrorDetail(
				"path",
				fmt.Sprintf("The path '%s' doesn't exist", call.URL()),
			),
		),
	).ErrorResponse)
}
