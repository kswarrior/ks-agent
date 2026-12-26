package android

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"ks-agent/internal/apperr"
	"ks-agent/internal/config"
	"ks-agent/internal/model"
)

const sessionOutputLimit = 24 * 1024

type session struct {
	mu sync.Mutex

	projectID   string
	projectPath string
	token       string
	status      string
	stage       string
	errText     string
	output      tailBuffer
	note        string

	serial         string
	avd            string
	sdkRoot        string
	packageName    string
	activity       string
	apkPath        string
	module         string
	androidProject bool
	width          int
	height         int
	rotation       int
	kvm            bool
	acceleration   string
	ramMB          int
	pid            int
	startedAt      *int64
	readyAt        *int64
	uiAttached     bool
	lastActive     time.Time
	runID          string

	ctx    context.Context
	cancel context.CancelFunc

	opMu sync.Mutex
	busy int
}

type emulator struct {
	cmd          *exec.Cmd
	pid          int
	owned        bool
	avd          string
	sdkRoot      string
	info         sdkInfo
	kvm          bool
	acceleration string
	ramMB        int
	startedAt    time.Time

	done     chan struct{}
	stopDone chan struct{}
	stopOnce sync.Once

	logMu  sync.Mutex
	logBuf tailBuffer

	// Guarded by Manager.mu.
	serial  string
	ready   bool
	exitErr error
}

type Manager struct {
	cfg *config.Config

	mu        sync.Mutex
	sessions  map[string]*session
	artifacts map[string]artifact
	emu       *emulator
	reaperOn  bool
	closed    bool

	bootSem  chan struct{}
	frameSem chan struct{}

	cacheMu     sync.Mutex
	frameData   []byte
	frameW      int
	frameH      int
	frameSerial string
	frameTime   time.Time

	// Injectable hooks for tests and deterministic tooling. Nil means use
	// the real adb / emulator implementation.
	adbRun     func(ctx context.Context, timeout time.Duration, info sdkInfo, args ...string) (string, error)
	rawCapture func(ctx context.Context, info sdkInfo, serial string) ([]byte, error)
	ensureHook func(ctx context.Context, s *session, logf func(string)) error
}

func New(cfg *config.Config) *Manager {
	if cfg == nil {
		cfg = &config.Config{}
	}
	m := &Manager{
		cfg:       cfg,
		sessions:  map[string]*session{},
		artifacts: map[string]artifact{},
		bootSem:   make(chan struct{}, 1),
		frameSem:  make(chan struct{}, 1),
	}
	m.bootSem <- struct{}{}
	m.frameSem <- struct{}{}
	return m
}

func (m *Manager) runADB(ctx context.Context, timeout time.Duration, info sdkInfo, args ...string) (string, error) {
	if m.adbRun != nil {
		return m.adbRun(ctx, timeout, info, args...)
	}
	return runADBTimeout(ctx, timeout, info, args...)
}

func (m *Manager) ensureEmulatorReady(ctx context.Context, s *session, logf func(string)) error {
	if m.ensureHook != nil {
		return m.ensureHook(ctx, s, logf)
	}
	return m.ensureEmulator(ctx, s, logf)
}

func (m *Manager) ramMB() int {
	n := m.cfg.AndroidRAMMB
	if n < 1024 {
		n = 2048
	}
	if n > 6144 {
		n = 6144
	}
	return n
}

func (m *Manager) cores() int {
	n := m.cfg.AndroidCores
	if n < 1 {
		n = 2
	}
	if n > 8 {
		n = 8
	}
	return n
}

func (m *Manager) bootTimeout() time.Duration {
	sec := m.cfg.AndroidBootTimeoutSec
	if sec <= 0 {
		sec = 600
	}
	return time.Duration(sec) * time.Second
}

func (m *Manager) installTimeout() time.Duration {
	sec := m.cfg.AndroidInstallTimeoutSec
	if sec <= 0 {
		sec = 300
	}
	return time.Duration(sec) * time.Second
}

func (m *Manager) idleTimeout() time.Duration {
	sec := m.cfg.AndroidIdleTimeoutSec
	if sec <= 0 {
		sec = 180
	}
	return time.Duration(sec) * time.Second
}

func newToken() (string, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("cannot generate Android preview token: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

func (m *Manager) sessionFor(projectID, projectPath, runID string) (*session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, apperr.Conflict("ks-agent is shutting down")
	}
	if s := m.sessions[projectID]; s != nil {
		s.mu.Lock()
		s.lastActive = time.Now()
		if runID != "" {
			s.runID = runID
		}
		if projectPath != "" {
			s.projectPath = projectPath
		}
		s.mu.Unlock()
		return s, nil
	}
	token, err := newToken()
	if err != nil {
		return nil, err
	}
	kvm, accel := detectKVM()
	pi := detectProject(projectPath)
	now := time.Now()
	nowMS := now.UnixMilli()
	ctx, cancel := context.WithCancel(context.Background())
	note := pi.Note
	if !kvm {
		note = joinNote(note, softAccelerationNote())
	}
	s := &session{
		projectID:      projectID,
		projectPath:    projectPath,
		token:          token,
		status:         "starting",
		stage:          "preparing",
		note:           note,
		module:         pi.Module,
		androidProject: pi.IsAndroid,
		width:          720,
		height:         1280,
		rotation:       0,
		kvm:            kvm,
		acceleration:   accel,
		ramMB:          m.ramMB(),
		startedAt:      &nowMS,
		lastActive:     now,
		runID:          runID,
		ctx:            ctx,
		cancel:         cancel,
	}
	s.output.max = sessionOutputLimit
	m.sessions[projectID] = s
	if !m.reaperOn {
		m.reaperOn = true
		go m.reaperLoop()
	}
	return s, nil
}

func joinNote(existing, add string) string {
	existing = strings.TrimSpace(existing)
	add = strings.TrimSpace(add)
	if add == "" {
		return existing
	}
	if existing == "" {
		return add
	}
	if strings.Contains(existing, add) {
		return existing
	}
	return existing + " " + add
}

func (m *Manager) sessionLog(s *session, line string) {
	line = strings.TrimRight(strings.TrimSpace(line), "\r")
	if line == "" {
		return
	}
	s.mu.Lock()
	s.output.Write([]byte(line + "\n"))
	s.mu.Unlock()
}

func (m *Manager) setStage(s *session, status, stage string) {
	s.mu.Lock()
	s.status = status
	s.stage = stage
	s.lastActive = time.Now()
	s.mu.Unlock()
}

func (m *Manager) checkSessionAlive(s *session) error {
	m.mu.Lock()
	current := m.sessions[s.projectID] == s
	m.mu.Unlock()
	if !current {
		return context.Canceled
	}
	if s.ctx.Err() != nil {
		return s.ctx.Err()
	}
	return nil
}

func (m *Manager) withSessionOp(projectID, projectPath, runID string, fn func(s *session, ctx context.Context) error) (model.AndroidStatus, error) {
	for attempt := 0; attempt < 4; attempt++ {
		s, err := m.sessionFor(projectID, projectPath, runID)
		if err != nil {
			return model.AndroidStatus{ProjectID: projectID, Status: "error", Stage: "error"}, err
		}
		s.opMu.Lock()
		m.mu.Lock()
		current := m.sessions[projectID] == s && !m.closed
		m.mu.Unlock()
		if !current || s.ctx.Err() != nil {
			s.opMu.Unlock()
			continue
		}
		s.mu.Lock()
		s.busy++
		s.lastActive = time.Now()
		s.mu.Unlock()
		err = fn(s, s.ctx)
		s.mu.Lock()
		if s.busy > 0 {
			s.busy--
		}
		s.lastActive = time.Now()
		if err != nil && s.ctx.Err() == nil {
			s.status = "error"
			s.stage = "error"
			s.errText = err.Error()
		}
		s.mu.Unlock()
		s.opMu.Unlock()
		return m.publicSession(s), err
	}
	return model.AndroidStatus{ProjectID: projectID, Status: "stopped", Stage: "stopped"}, context.Canceled
}

func (m *Manager) publicSession(s *session) model.AndroidStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := model.AndroidStatus{
		ProjectID:      s.projectID,
		Status:         s.status,
		Stage:          s.stage,
		Token:          s.token,
		Serial:         s.serial,
		AVD:            s.avd,
		PackageName:    s.packageName,
		Activity:       s.activity,
		APKPath:        s.apkPath,
		Module:         s.module,
		SDKRoot:        s.sdkRoot,
		AndroidProject: s.androidProject,
		Width:          s.width,
		Height:         s.height,
		Rotation:       s.rotation,
		KVM:            s.kvm,
		Acceleration:   s.acceleration,
		RAMMB:          s.ramMB,
		PID:            s.pid,
		StartedAt:      s.startedAt,
		ReadyAt:        s.readyAt,
		Output:         s.output.String(),
		UIAttached:     s.uiAttached,
		Note:           s.note,
	}
	if s.errText != "" {
		e := s.errText
		st.Error = &e
	}
	if s.token != "" {
		st.StreamPath = "/api/projects/" + s.projectID + "/android/stream"
	}
	return st
}

func (m *Manager) Status(projectID, projectPath string) model.AndroidStatus {
	m.mu.Lock()
	s := m.sessions[projectID]
	art, hasArt := m.artifacts[projectID]
	m.mu.Unlock()
	if s != nil {
		return m.publicSession(s)
	}
	pi := detectProject(projectPath)
	kvm, accel := detectKVM()
	st := model.AndroidStatus{
		ProjectID:      projectID,
		Status:         "stopped",
		Stage:          "idle",
		AndroidProject: pi.IsAndroid,
		Module:         pi.Module,
		Rotation:       0,
		KVM:            kvm,
		Acceleration:   accel,
		RAMMB:          m.ramMB(),
		Note:           pi.Note,
	}
	if hasArt {
		st.PackageName = art.PackageName
		st.Activity = art.Activity
		st.APKPath = art.APKPath
		if art.Module != "" {
			st.Module = art.Module
		}
	}
	return st
}

func (m *Manager) Token(projectID string) string {
	m.mu.Lock()
	s := m.sessions[projectID]
	m.mu.Unlock()
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.token
}

func (m *Manager) ValidateToken(projectID, token string) bool {
	want := m.Token(projectID)
	if want == "" || token == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(want), []byte(token)) == 1
}

func (m *Manager) sessionWithToken(projectID, token string) (*session, error) {
	m.mu.Lock()
	s := m.sessions[projectID]
	m.mu.Unlock()
	if s == nil {
		return nil, apperr.NotFound("Android preview is not running for this project")
	}
	if !m.ValidateToken(projectID, token) {
		return nil, apperr.New(403, "invalid Android preview token")
	}
	return s, nil
}

func (m *Manager) MarkUIAttached(projectID string) {
	m.mu.Lock()
	s := m.sessions[projectID]
	m.mu.Unlock()
	if s == nil {
		return
	}
	s.mu.Lock()
	s.uiAttached = true
	s.lastActive = time.Now()
	s.mu.Unlock()
}

func (m *Manager) Start(projectID, projectPath, runID string) (model.AndroidStatus, error) {
	return m.withSessionOp(projectID, projectPath, runID, func(s *session, ctx context.Context) error {
		logf := func(line string) { m.sessionLog(s, line) }
		return m.startEmulator(s, ctx, logf)
	})
}

func (m *Manager) startEmulator(s *session, ctx context.Context, logf func(string)) error {
	s.mu.Lock()
	s.errText = ""
	if s.status != "running" {
		s.status = "starting"
		s.stage = "starting emulator"
	}
	s.mu.Unlock()
	if err := m.ensureEmulatorReady(ctx, s, logf); err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	s.mu.Lock()
	s.status = "running"
	s.stage = "emulator ready"
	s.errText = ""
	if s.readyAt == nil {
		s.readyAt = &now
	}
	s.mu.Unlock()
	logf("Android emulator ready.")
	return nil
}

func validateLaunchOptions(opts *LaunchOptions) error {
	module, err := normalizeModule(opts.Module)
	if err != nil {
		return apperr.BadRequest("%s", err.Error())
	}
	opts.Module = module
	if opts.Package != "" && !validPackageName(opts.Package) {
		return apperr.BadRequest("invalid Android package name %q", opts.Package)
	}
	if opts.Activity != "" {
		normalized, ok := normalizeActivityName(opts.Activity)
		if !ok {
			return apperr.BadRequest("invalid Android activity name %q", opts.Activity)
		}
		opts.Activity = normalized
	}
	if strings.ContainsRune(opts.APK, 0) {
		return apperr.BadRequest("invalid APK path")
	}
	return nil
}

func (m *Manager) Launch(projectID, projectPath, runID string, opts LaunchOptions) (model.AndroidStatus, error) {
	if err := validateLaunchOptions(&opts); err != nil {
		return model.AndroidStatus{ProjectID: projectID, Status: "error", Stage: "error"}, err
	}
	return m.withSessionOp(projectID, projectPath, runID, func(s *session, ctx context.Context) error {
		return m.launchSession(s, ctx, projectPath, opts)
	})
}

func hasExplicitLaunchTarget(opts LaunchOptions) bool {
	return strings.TrimSpace(opts.APK) != "" ||
		strings.TrimSpace(opts.Module) != "" ||
		strings.TrimSpace(opts.Package) != "" ||
		strings.TrimSpace(opts.Activity) != ""
}

func (m *Manager) launchSession(s *session, ctx context.Context, projectPath string, opts LaunchOptions) error {
	m.mu.Lock()
	cached, hasCache := m.artifacts[s.projectID]
	m.mu.Unlock()
	logf := func(line string) { m.sessionLog(s, line) }
	s.mu.Lock()
	s.errText = ""
	s.status = "starting"
	s.stage = "preparing Android preview"
	s.lastActive = time.Now()
	s.mu.Unlock()

	var art artifact
	reuse := opts.Reuse && hasCache && fileExists(cached.APKPath)
	if reuse && opts.Module != "" && cached.Module != opts.Module {
		reuse = false
	}
	if reuse {
		art = cached
		if opts.Package != "" {
			art.PackageName = opts.Package
		}
		if opts.Activity != "" {
			art.Activity = opts.Activity
		}
		logf("Reusing last built APK: " + art.APKPath)
	} else if !hasExplicitLaunchTarget(opts) && !detectProject(projectPath).IsAndroid {
		logf("No Android Gradle project detected; starting the Android emulator home screen.")
		s.mu.Lock()
		s.packageName = ""
		s.activity = ""
		s.apkPath = ""
		s.module = ""
		s.androidProject = false
		s.mu.Unlock()
		return m.startEmulator(s, ctx, logf)
	} else {
		m.setStage(s, "building", "building APK")
		var err error
		art, err = m.buildAPK(ctx, projectPath, opts, logf)
		if err != nil {
			return err
		}
		m.mu.Lock()
		m.artifacts[s.projectID] = art
		m.mu.Unlock()
	}
	if err := validateLaunchMetadata(art.PackageName, art.Activity); err != nil {
		return err
	}
	s.mu.Lock()
	s.apkPath = art.APKPath
	s.packageName = art.PackageName
	s.activity = art.Activity
	s.module = art.Module
	s.status = "starting"
	s.stage = "booting Android emulator"
	s.mu.Unlock()

	if err := m.ensureEmulatorReady(ctx, s, logf); err != nil {
		return err
	}
	m.mu.Lock()
	emu := m.emu
	var info sdkInfo
	serial := ""
	ready := false
	if emu != nil {
		info = emu.info
		serial = emu.serial
		ready = emu.ready
	}
	m.mu.Unlock()
	if emu == nil || !ready || serial == "" {
		return apperr.BadRequest("Android emulator is not ready")
	}

	m.setStage(s, "installing", "installing APK")
	logf("Installing " + filepath.Base(art.APKPath))
	if err := m.adbInstall(ctx, s, info, serial, art.APKPath, logf); err != nil {
		return err
	}
	if art.Activity == "" {
		act := m.resolveActivity(ctx, info, serial, art.PackageName)
		if act != "" {
			art.Activity = act
			s.mu.Lock()
			s.activity = act
			s.mu.Unlock()
		}
	}
	m.mu.Lock()
	m.artifacts[s.projectID] = art
	m.mu.Unlock()

	m.setStage(s, "launching", "launching app")
	if err := m.adbLaunch(ctx, s, info, serial, art.PackageName, art.Activity, true, logf); err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	s.mu.Lock()
	s.status = "running"
	s.stage = "app launched"
	s.packageName = art.PackageName
	s.activity = art.Activity
	s.apkPath = art.APKPath
	s.module = art.Module
	s.errText = ""
	if s.readyAt == nil {
		s.readyAt = &now
	}
	s.lastActive = time.Now()
	s.mu.Unlock()
	target := art.PackageName
	if art.Activity != "" {
		target += " (" + art.Activity + ")"
	}
	logf("Android app launched: " + target)
	return nil
}

func (m *Manager) Build(projectID, projectPath, runID string, opts LaunchOptions) (model.AndroidStatus, error) {
	if err := validateLaunchOptions(&opts); err != nil {
		return model.AndroidStatus{ProjectID: projectID, Status: "error", Stage: "error"}, err
	}
	return m.withSessionOp(projectID, projectPath, runID, func(s *session, ctx context.Context) error {
		logf := func(line string) { m.sessionLog(s, line) }
		s.mu.Lock()
		s.errText = ""
		s.status = "building"
		s.stage = "building APK"
		s.lastActive = time.Now()
		s.mu.Unlock()
		art, err := m.buildAPK(ctx, projectPath, opts, logf)
		if err != nil {
			return err
		}
		m.mu.Lock()
		m.artifacts[s.projectID] = art
		m.mu.Unlock()
		s.mu.Lock()
		s.apkPath = art.APKPath
		s.packageName = art.PackageName
		s.activity = art.Activity
		s.module = art.Module
		s.status = "stopped"
		s.stage = "APK built"
		s.errText = ""
		s.mu.Unlock()
		logf("APK built: " + art.APKPath)
		return nil
	})
}

func (m *Manager) Install(projectID, projectPath, runID string, opts LaunchOptions) (model.AndroidStatus, error) {
	if opts.APK == "" && opts.Module == "" && opts.Package == "" && opts.Activity == "" {
		opts.Reuse = true
	}
	return m.Launch(projectID, projectPath, runID, opts)
}

func (m *Manager) Restart(projectID, projectPath, runID string, opts LaunchOptions) (model.AndroidStatus, error) {
	if err := validateLaunchOptions(&opts); err != nil {
		return model.AndroidStatus{ProjectID: projectID, Status: "error", Stage: "error"}, err
	}
	if opts.APK == "" && opts.Module == "" && opts.Package == "" && opts.Activity == "" {
		opts.Reuse = true
	}
	return m.withSessionOp(projectID, projectPath, runID, func(s *session, ctx context.Context) error {
		logf := func(line string) { m.sessionLog(s, line) }
		s.mu.Lock()
		pkg := s.packageName
		act := s.activity
		s.mu.Unlock()
		m.mu.Lock()
		emu := m.emu
		ready := false
		var info sdkInfo
		serial := ""
		if emu != nil {
			info = emu.info
			serial = emu.serial
			ready = emu.ready
		}
		m.mu.Unlock()
		if ready && serial != "" && pkg != "" {
			s.mu.Lock()
			s.errText = ""
			s.status = "launching"
			s.stage = "restarting app"
			s.mu.Unlock()
			if err := m.adbLaunch(ctx, s, info, serial, pkg, act, true, logf); err != nil {
				return err
			}
			s.mu.Lock()
			s.status = "running"
			s.stage = "app restarted"
			s.errText = ""
			s.lastActive = time.Now()
			s.mu.Unlock()
			logf("Android app restarted: " + pkg)
			return nil
		}
		return m.launchSession(s, ctx, projectPath, opts)
	})
}

func (m *Manager) Stop(projectID string) model.AndroidStatus {
	m.mu.Lock()
	s := m.sessions[projectID]
	if s != nil {
		delete(m.sessions, projectID)
	}
	m.mu.Unlock()
	if s != nil {
		s.mu.Lock()
		s.status = "stopped"
		s.stage = "stopped"
		s.uiAttached = false
		s.errText = ""
		s.lastActive = time.Now()
		cancel := s.cancel
		s.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		m.sessionLog(s, "Android preview stopped")
	}
	m.stopEmulatorIfIdle()
	if s == nil {
		return model.AndroidStatus{ProjectID: projectID, Status: "stopped", Stage: "stopped"}
	}
	return m.publicSession(s)
}

func (m *Manager) StopAll() { m.Close() }

func (m *Manager) Close() {
	m.mu.Lock()
	m.closed = true
	sessions := make([]*session, 0, len(m.sessions))
	for id, s := range m.sessions {
		sessions = append(sessions, s)
		delete(m.sessions, id)
	}
	emu := m.emu
	m.emu = nil
	m.mu.Unlock()
	for _, s := range sessions {
		s.mu.Lock()
		s.status = "stopped"
		s.stage = "stopped"
		cancel := s.cancel
		s.mu.Unlock()
		if cancel != nil {
			cancel()
		}
	}
	m.clearFrameCache()
	if emu != nil {
		m.stopEmu(emu)
	}
}

func (m *Manager) ReleaseForRun(projectID, runID string) {
	// Keep the session alive after an agent run finishes: the Android Preview
	// window opens from tool events and needs the emulator to stay up long
	// enough to connect and show the launched app. The idle reaper releases
	// the emulator after the preview window stops fetching frames (or idle
	// timeout for headless runs), and an explicit stop action still wins.
	m.mu.Lock()
	s := m.sessions[projectID]
	m.mu.Unlock()
	if s == nil {
		return
	}
	s.mu.Lock()
	if runID != "" && s.runID == runID {
		s.runID = ""
	}
	s.mu.Unlock()
}

func (m *Manager) reaperLoop() {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for range ticker.C {
		cutoff := time.Now().Add(-m.idleTimeout())
		var expire []string
		m.mu.Lock()
		if m.closed {
			m.reaperOn = false
			m.mu.Unlock()
			return
		}
		for id, s := range m.sessions {
			s.mu.Lock()
			busy := s.busy > 0
			last := s.lastActive
			s.mu.Unlock()
			if !busy && last.Before(cutoff) {
				expire = append(expire, id)
			}
		}
		empty := len(m.sessions) == 0
		if empty {
			m.reaperOn = false
		}
		m.mu.Unlock()
		for _, id := range expire {
			m.Stop(id)
		}
		if empty {
			return
		}
	}
}

func (m *Manager) acquireBoot(ctx context.Context) error {
	select {
	case <-m.bootSem:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (m *Manager) releaseBoot() {
	m.bootSem <- struct{}{}
}

func (e *emulator) appendLog(line string) {
	e.logMu.Lock()
	if e.logBuf.max <= 0 {
		e.logBuf.max = 32 * 1024
	}
	e.logBuf.Write([]byte(line + "\n"))
	e.logMu.Unlock()
}

func (e *emulator) logTail() string {
	e.logMu.Lock()
	defer e.logMu.Unlock()
	return e.logBuf.String()
}

func (m *Manager) installEmu(emu *emulator) {
	m.mu.Lock()
	m.emu = emu
	m.mu.Unlock()
}

func (m *Manager) removeEmu(emu *emulator) {
	if emu == nil {
		return
	}
	m.mu.Lock()
	if m.emu == emu {
		m.emu = nil
	}
	m.mu.Unlock()
}

func (m *Manager) stopEmu(emu *emulator) {
	if emu == nil {
		return
	}
	emu.stopOnce.Do(func() {
		if emu.owned && emu.pid > 0 {
			alreadyDone := false
			select {
			case <-emu.done:
				alreadyDone = true
			default:
			}
			if !alreadyDone {
				_ = syscall.Kill(-emu.pid, syscall.SIGTERM)
				select {
				case <-emu.done:
				case <-time.After(4 * time.Second):
					_ = syscall.Kill(-emu.pid, syscall.SIGKILL)
					select {
					case <-emu.done:
					case <-time.After(2 * time.Second):
					}
				}
			}
		}
		close(emu.stopDone)
	})
	<-emu.stopDone
}

func (m *Manager) stopEmulatorIfIdle() {
	m.mu.Lock()
	if len(m.sessions) > 0 {
		m.mu.Unlock()
		return
	}
	emu := m.emu
	m.emu = nil
	m.mu.Unlock()
	if emu == nil {
		return
	}
	m.clearFrameCache()
	m.stopEmu(emu)
}

func (m *Manager) clearFrameCache() {
	m.cacheMu.Lock()
	m.frameData = nil
	m.frameW = 0
	m.frameH = 0
	m.frameSerial = ""
	m.frameTime = time.Time{}
	m.cacheMu.Unlock()
}

func (m *Manager) emuUsable(ctx context.Context, emu *emulator) bool {
	if emu == nil {
		return false
	}
	m.mu.Lock()
	ready := emu.ready
	owned := emu.owned
	serial := emu.serial
	info := emu.info
	m.mu.Unlock()
	if !ready || serial == "" {
		return false
	}
	if !owned {
		checkCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		out, err := runADBOutput(checkCtx, info, "-s", serial, "get-state")
		if err != nil || strings.TrimSpace(out) != "device" {
			return false
		}
	}
	return true
}

func (m *Manager) ensureEmulator(ctx context.Context, s *session, logf func(string)) error {
	if err := m.acquireBoot(ctx); err != nil {
		return err
	}
	defer m.releaseBoot()
	if err := m.checkSessionAlive(s); err != nil {
		return err
	}
	m.mu.Lock()
	existing := m.emu
	m.mu.Unlock()
	if existing != nil {
		if m.emuUsable(ctx, existing) {
			m.attachSessionToEmu(s, existing)
			return nil
		}
		m.removeEmu(existing)
		m.clearFrameCache()
		m.stopEmu(existing)
	}
	provisional := discoverSDK(m.cfg)
	if provisional.ADB != "" {
		if ext, ok := m.findExistingEmulator(ctx, provisional); ok {
			m.installEmu(ext)
			m.attachSessionToEmu(s, ext)
			logf("Using already running Android emulator " + ext.serial)
			return nil
		}
	}
	if err := m.checkSessionAlive(s); err != nil {
		return err
	}
	m.setStage(s, "starting", "checking Android SDK")
	logf("Preparing Android SDK, AVD and emulator on demand")
	info, err := ensureSDKAndAVD(ctx, m.cfg, logf)
	if err != nil {
		return err
	}
	if err := m.checkSessionAlive(s); err != nil {
		return err
	}
	m.setStage(s, "starting", "starting Android emulator")
	s.mu.Lock()
	s.sdkRoot = info.Root
	s.avd = info.AVDName
	s.mu.Unlock()
	kvm, accel := detectKVM()
	ramMB := m.ramMB()
	cores := m.cores()
	before := listADBDevices(ctx, info.ADB)
	args := []string{
		"-avd", info.AVDName,
		"-no-window", "-no-audio", "-no-boot-anim",
		"-no-snapshot", "-no-metrics",
		"-gpu", "swiftshader_indirect",
		"-memory", fmt.Sprintf("%d", ramMB),
		"-cores", fmt.Sprintf("%d", cores),
	}
	if kvm {
		args = append(args, "-accel", "on")
	} else {
		args = append(args, "-accel", "off")
	}
	env := toolEnv(info)
	if !kvm {
		env = append(env, "ANDROID_I_WANT_MY_TCG=yes")
	}
	cmd := exec.Command(info.Emulator, args...)
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	emu := &emulator{
		cmd:          cmd,
		owned:        true,
		avd:          info.AVDName,
		sdkRoot:      info.Root,
		info:         info,
		kvm:          kvm,
		acceleration: accel,
		ramMB:        ramMB,
		startedAt:    time.Now(),
		done:         make(chan struct{}),
		stopDone:     make(chan struct{}),
	}
	var emuTail tailBuffer
	emuTail.max = 64 * 1024
	writer := &streamLogWriter{
		logf: func(line string) {
			if strings.TrimSpace(line) == "" {
				return
			}
			emu.appendLog(line)
			logf(line)
		},
		tail: &emuTail,
	}
	cmd.Stdout = writer
	cmd.Stderr = writer
	if err := cmd.Start(); err != nil {
		return apperr.BadRequest("cannot start Android emulator: %v", err)
	}
	emu.pid = cmd.Process.Pid
	go func() {
		waitErr := cmd.Wait()
		writer.Flush()
		m.mu.Lock()
		emu.exitErr = waitErr
		emu.ready = false
		isCurrent := m.emu == emu
		if isCurrent {
			m.emu = nil
		}
		m.mu.Unlock()
		close(emu.done)
		if isCurrent {
			m.clearFrameCache()
			m.markEmulatorExited(emu, waitErr)
		}
		log.Printf("ks-agent: Android emulator pid %d exited: %v", emu.pid, waitErr)
	}()
	m.installEmu(emu)
	accelLabel := "KVM hardware acceleration"
	if !kvm {
		accelLabel = "software emulation (TCG); boot may take several minutes"
	}
	s.mu.Lock()
	s.serial = ""
	s.pid = emu.pid
	s.kvm = kvm
	s.acceleration = accel
	s.ramMB = ramMB
	s.sdkRoot = info.Root
	s.avd = info.AVDName
	if !kvm {
		s.note = joinNote(s.note, softAccelerationNote())
	}
	s.mu.Unlock()
	logf(fmt.Sprintf("Starting Android emulator %s (%d MB RAM, %d cores, %s)", info.AVDName, ramMB, cores, accelLabel))
	m.setStage(s, "starting", "booting Android emulator")
	serial, err := m.waitForBoot(ctx, s, emu, info, before, logf)
	if err != nil {
		m.removeEmu(emu)
		m.stopEmu(emu)
		return err
	}
	m.postBootSetup(ctx, info, serial)
	m.mu.Lock()
	emu.serial = serial
	emu.ready = true
	m.mu.Unlock()
	s.mu.Lock()
	s.serial = serial
	s.stage = "emulator ready"
	s.mu.Unlock()
	m.attachSessionToEmu(s, emu)
	logf("Android emulator booted: " + serial)
	return nil
}

func (m *Manager) attachSessionToEmu(s *session, emu *emulator) {
	m.mu.Lock()
	serial := emu.serial
	ready := emu.ready
	kvm := emu.kvm
	accel := emu.acceleration
	ram := emu.ramMB
	pid := emu.pid
	avd := emu.avd
	sdkRoot := emu.sdkRoot
	owned := emu.owned
	m.mu.Unlock()
	if !ready || serial == "" {
		return
	}
	s.mu.Lock()
	s.serial = serial
	s.kvm = kvm
	s.acceleration = accel
	s.ramMB = ram
	s.pid = pid
	if avd != "" {
		s.avd = avd
	}
	if sdkRoot != "" {
		s.sdkRoot = sdkRoot
	}
	if s.width == 0 {
		s.width = 720
	}
	if s.height == 0 {
		s.height = 1280
	}
	if !owned {
		s.note = joinNote(s.note, "Using an already running Android emulator; it will not be stopped automatically.")
	} else if !kvm {
		s.note = joinNote(s.note, softAccelerationNote())
	}
	s.mu.Unlock()
}

func (m *Manager) findExistingEmulator(ctx context.Context, info sdkInfo) (*emulator, bool) {
	devices := listADBDevices(ctx, info.ADB)
	serials := make([]string, 0, len(devices))
	for serial := range devices {
		serials = append(serials, serial)
	}
	sort.Strings(serials)
	for _, serial := range serials {
		if !strings.HasPrefix(serial, "emulator-") || devices[serial] != "device" {
			continue
		}
		out, err := runADBTimeout(ctx, 6*time.Second, info, "-s", serial, "shell", "getprop", "sys.boot_completed")
		if err == nil && strings.TrimSpace(out) == "1" {
			kvm, accel := detectKVM()
			emu := &emulator{
				pid:          0,
				owned:        false,
				avd:          "existing",
				sdkRoot:      info.Root,
				info:         info,
				kvm:          kvm,
				acceleration: accel,
				ramMB:        m.ramMB(),
				startedAt:    time.Now(),
				done:         make(chan struct{}),
				stopDone:     make(chan struct{}),
				serial:       serial,
				ready:        true,
			}
			return emu, true
		}
	}
	return nil, false
}

func (m *Manager) waitForBoot(ctx context.Context, s *session, emu *emulator, info sdkInfo, before map[string]string, logf func(string)) (string, error) {
	timeout := m.bootTimeout()
	deadline := time.Now().Add(timeout)
	started := time.Now()
	serial := ""
	lastProgress := time.Now()
	ticker := time.NewTicker(1500 * time.Millisecond)
	defer ticker.Stop()
	for {
		if serial == "" {
			devices := listADBDevices(ctx, info.ADB)
			var found []string
			for devSerial := range devices {
				if _, existed := before[devSerial]; !existed && strings.HasPrefix(devSerial, "emulator-") {
					found = append(found, devSerial)
				}
			}
			sort.Strings(found)
			if len(found) > 0 {
				serial = found[0]
				s.mu.Lock()
				s.serial = serial
				s.mu.Unlock()
				m.setStage(s, "starting", "waiting for Android boot")
				logf("Waiting for Android emulator " + serial + " to finish booting")
			}
		}
		if serial != "" {
			out, err := m.runADB(ctx, 8*time.Second, info, "-s", serial, "shell", "getprop", "sys.boot_completed")
			if err == nil && strings.TrimSpace(out) == "1" {
				return serial, nil
			}
		}
		if time.Now().After(deadline) {
			note := ""
			if !emu.kvm {
				note = " KVM acceleration is unavailable; software emulation can be very slow."
			}
			return "", apperr.New(504, "Android emulator did not boot within %ds.%s%s", int(timeout.Seconds()), note, formatTail(emu.logTail(), 1000))
		}
		if time.Since(lastProgress) >= 30*time.Second {
			lastProgress = time.Now()
			elapsed := int(time.Since(started).Seconds())
			logf(fmt.Sprintf("Still booting Android emulator (%ds elapsed)...", elapsed))
			m.setStage(s, "starting", fmt.Sprintf("booting Android emulator (%ds elapsed)", elapsed))
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-emu.done:
			m.mu.Lock()
			exitErr := emu.exitErr
			m.mu.Unlock()
			return "", apperr.BadRequest("Android emulator exited before boot completed: %v%s", exitErr, formatTail(emu.logTail(), 1000))
		case <-ticker.C:
		}
	}
}

func formatTail(text string, max int) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	if max > 0 && len(text) > max {
		text = text[len(text)-max:]
	}
	return "\n" + text
}

func (m *Manager) postBootSetup(ctx context.Context, info sdkInfo, serial string) {
	cmd := "settings put global window_animation_scale 0; settings put global transition_animation_scale 0; settings put global animator_duration_scale 0; wm dismiss-keyguard"
	_, _ = m.runADB(ctx, 25*time.Second, info, "-s", serial, "shell", cmd)
}

func (m *Manager) markEmulatorExited(emu *emulator, waitErr error) {
	m.mu.Lock()
	sessions := make([]*session, 0, len(m.sessions))
	for _, s := range m.sessions {
		sessions = append(sessions, s)
	}
	m.mu.Unlock()
	msg := "Android emulator exited unexpectedly"
	if waitErr != nil {
		msg += ": " + waitErr.Error()
	}
	for _, s := range sessions {
		s.mu.Lock()
		if s.status != "stopped" && s.status != "error" && ((emu.pid > 0 && s.pid == emu.pid) || (emu.serial != "" && s.serial == emu.serial)) {
			s.status = "error"
			s.stage = "emulator exited"
			s.errText = msg
			s.serial = ""
		}
		s.mu.Unlock()
	}
}

func listADBDevices(ctx context.Context, adb string) map[string]string {
	out := map[string]string{}
	if adb == "" {
		return out
	}
	cmdCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cmdCtx, adb, "devices")
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		return out
	}
	for _, line := range strings.Split(stdout.String(), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "List of devices") || strings.HasPrefix(line, "*") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		serial := fields[0]
		state := fields[1]
		if strings.HasPrefix(serial, "emulator-") {
			out[serial] = state
		}
	}
	return out
}

func runADBOutput(ctx context.Context, info sdkInfo, args ...string) (string, error) {
	if info.ADB == "" {
		return "", errors.New("adb is not available")
	}
	cmd := exec.CommandContext(ctx, info.ADB, args...)
	cmd.Env = toolEnv(info)
	var out tailBuffer
	out.max = 256 * 1024
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	return strings.TrimSpace(out.String()), err
}

func runADBTimeout(parent context.Context, timeout time.Duration, info sdkInfo, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	return runADBOutput(ctx, info, args...)
}

func (m *Manager) adbInstall(ctx context.Context, s *session, info sdkInfo, serial, apkPath string, logf func(string)) error {
	timeout := m.installTimeout()
	out, err := m.runADB(ctx, timeout, info, "-s", serial, "install", "-r", "-t", apkPath)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return apperr.BadRequest("adb install timed out after %ds: %s", int(timeout.Seconds()), tailText(out, 600))
		}
		return apperr.BadRequest("adb install failed: %v%s", err, formatTail(out, 1200))
	}
	lower := strings.ToLower(out)
	if strings.Contains(lower, "failure") && !strings.Contains(lower, "success") {
		return apperr.BadRequest("adb install failed%s", formatTail(out, 1200))
	}
	logf(tailText(out, 400))
	return nil
}

func (m *Manager) adbLaunch(ctx context.Context, s *session, info sdkInfo, serial, pkg, activity string, forceStop bool, logf func(string)) error {
	if forceStop {
		_, _ = m.runADB(ctx, 20*time.Second, info, "-s", serial, "shell", "am", "force-stop", pkg)
	}
	component := componentFor(pkg, activity)
	if activity != "" && strings.Contains(component, "/") {
		out, err := m.runADB(ctx, 120*time.Second, info, "-s", serial, "shell", "am", "start", "-W", "-n", component)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return apperr.BadRequest("failed to launch Android activity %s: %v%s", component, err, formatTail(out, 1000))
		}
		lower := strings.ToLower(out)
		if strings.Contains(lower, "error:") || strings.Contains(lower, "exception") || strings.Contains(lower, "does not exist") {
			return apperr.BadRequest("failed to launch Android activity %s%s", component, formatTail(out, 1000))
		}
		logf(tailText(out, 400))
		return nil
	}
	out, err := m.runADB(ctx, 120*time.Second, info, "-s", serial, "shell", "monkey", "-p", pkg, "-c", "android.intent.category.LAUNCHER", "1")
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return apperr.BadRequest("failed to launch Android package %s: %v%s", pkg, err, formatTail(out, 1000))
	}
	lower := strings.ToLower(out)
	if strings.Contains(lower, "no activities found") || strings.Contains(lower, "aborted") {
		return apperr.BadRequest("failed to launch Android package %s%s", pkg, formatTail(out, 1000))
	}
	logf(tailText(out, 400))
	return nil
}

func (m *Manager) resolveActivity(ctx context.Context, info sdkInfo, serial, pkg string) string {
	out, err := m.runADB(ctx, 20*time.Second, info, "-s", serial, "shell", "cmd", "package", "resolve-activity", "--brief", "-c", "android.intent.category.LAUNCHER", pkg)
	if err != nil {
		return ""
	}
	lines := strings.Split(out, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if !strings.Contains(line, "/") {
			continue
		}
		act := line
		if strings.HasPrefix(line, pkg+"/") {
			act = strings.TrimPrefix(line, pkg+"/")
		}
		if normalized, ok := normalizeActivityName(act); ok {
			return normalized
		}
	}
	return ""
}

func (m *Manager) runningEmulator(projectID, token string) (*session, sdkInfo, string, error) {
	s, err := m.sessionWithToken(projectID, token)
	if err != nil {
		return nil, sdkInfo{}, "", err
	}
	m.mu.Lock()
	emu := m.emu
	var info sdkInfo
	serial := ""
	ready := false
	if emu != nil {
		info = emu.info
		serial = emu.serial
		ready = emu.ready
	}
	m.mu.Unlock()
	if emu == nil || !ready || serial == "" {
		return nil, sdkInfo{}, "", apperr.Conflict("Android emulator is not running. Start Android Preview first.")
	}
	s.mu.Lock()
	s.serial = serial
	s.lastActive = time.Now()
	sCtx := s.ctx
	s.mu.Unlock()
	if sCtx.Err() != nil {
		return nil, sdkInfo{}, "", apperr.Conflict("Android preview session is no longer active")
	}
	return s, info, serial, nil
}

func (m *Manager) Frame(ctx context.Context, projectID, token string) ([]byte, error) {
	s, info, serial, err := m.runningEmulator(projectID, token)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.uiAttached = true
	s.lastActive = time.Now()
	sCtx := s.ctx
	s.mu.Unlock()
	data, w, h, err := m.captureFrame(ctx, sCtx, info, serial)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, apperr.New(503, "Android screenshot interrupted: %v", err)
		}
		return nil, apperr.New(503, "Android screenshot failed: %v", err)
	}
	s.mu.Lock()
	if w > 0 && h > 0 {
		s.width = w
		s.height = h
	}
	s.lastActive = time.Now()
	s.mu.Unlock()
	return data, nil
}

func (m *Manager) captureFrame(requestCtx, sessionCtx context.Context, info sdkInfo, serial string) ([]byte, int, int, error) {
	select {
	case <-m.frameSem:
	case <-requestCtx.Done():
		return nil, 0, 0, requestCtx.Err()
	case <-sessionCtx.Done():
		return nil, 0, 0, sessionCtx.Err()
	}
	defer func() { m.frameSem <- struct{}{} }()
	m.cacheMu.Lock()
	if m.frameData != nil && m.frameSerial == serial && time.Since(m.frameTime) < 350*time.Millisecond {
		data := append([]byte(nil), m.frameData...)
		w, h := m.frameW, m.frameH
		m.cacheMu.Unlock()
		return data, w, h, nil
	}
	m.cacheMu.Unlock()
	capCtx, cancel := context.WithTimeout(sessionCtx, 60*time.Second)
	defer cancel()
	var raw []byte
	if m.rawCapture != nil {
		var err error
		raw, err = m.rawCapture(capCtx, info, serial)
		if err != nil {
			if capCtx.Err() != nil {
				return nil, 0, 0, capCtx.Err()
			}
			return nil, 0, 0, err
		}
	} else {
		if info.ADB == "" {
			return nil, 0, 0, errors.New("adb is not available")
		}
		cmd := exec.CommandContext(capCtx, info.ADB, "-s", serial, "exec-out", "screencap")
		cmd.Env = toolEnv(info)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			if errors.Is(capCtx.Err(), context.DeadlineExceeded) {
				return nil, 0, 0, errors.New("screencap timed out after 60s")
			}
			if capCtx.Err() != nil {
				return nil, 0, 0, capCtx.Err()
			}
			return nil, 0, 0, fmt.Errorf("%v: %s", err, strings.TrimSpace(stderr.String()))
		}
		raw = stdout.Bytes()
	}
	img, err := decodeScreenshot(raw)
	if err != nil {
		return nil, 0, 0, err
	}
	jpegData, err := encodeJPEG(img, 82)
	if err != nil {
		return nil, 0, 0, err
	}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	m.cacheMu.Lock()
	m.frameData = jpegData
	m.frameW = w
	m.frameH = h
	m.frameSerial = serial
	m.frameTime = time.Now()
	m.cacheMu.Unlock()
	return jpegData, w, h, nil
}

func (m *Manager) Screenshot(ctx context.Context, projectID, token string) (string, error) {
	data, err := m.Frame(ctx, projectID, token)
	if err != nil {
		return "", err
	}
	base := strings.TrimSpace(m.cfg.ConfigDir)
	if base == "" {
		base = filepath.Join(os.TempDir(), "ks-agent")
	}
	dir := filepath.Join(absPathClean(base), "android", "screenshots")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", apperr.BadRequest("cannot create screenshot directory: %v", err)
	}
	name := fmt.Sprintf("%s-%d.jpg", sanitizeFilePart(projectID), time.Now().UnixMilli())
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return "", apperr.BadRequest("cannot save screenshot: %v", err)
	}
	return path, nil
}

func sanitizeFilePart(value string) string {
	var b strings.Builder
	for _, r := range value {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "project"
	}
	return b.String()
}

type Input struct {
	Type       string `json:"type"`
	X          int    `json:"x"`
	Y          int    `json:"y"`
	X2         int    `json:"x2"`
	Y2         int    `json:"y2"`
	DurationMS int    `json:"durationMs"`
	Text       string `json:"text"`
	Key        string `json:"key"`
	Rotation   *int   `json:"rotation"`
}

var keyAllowlist = map[string]string{
	"back":               "KEYCODE_BACK",
	"home":               "KEYCODE_HOME",
	"recents":            "KEYCODE_APP_SWITCH",
	"recent":             "KEYCODE_APP_SWITCH",
	"app_switch":         "KEYCODE_APP_SWITCH",
	"appswitch":          "KEYCODE_APP_SWITCH",
	"enter":              "KEYCODE_ENTER",
	"del":                "KEYCODE_DEL",
	"delete":             "KEYCODE_DEL",
	"backspace":          "KEYCODE_DEL",
	"tab":                "KEYCODE_TAB",
	"escape":             "KEYCODE_ESCAPE",
	"esc":                "KEYCODE_ESCAPE",
	"space":              "KEYCODE_SPACE",
	"up":                 "KEYCODE_DPAD_UP",
	"down":               "KEYCODE_DPAD_DOWN",
	"left":               "KEYCODE_DPAD_LEFT",
	"right":              "KEYCODE_DPAD_RIGHT",
	"power":              "KEYCODE_POWER",
	"menu":               "KEYCODE_MENU",
	"volume_up":          "KEYCODE_VOLUME_UP",
	"volumeup":           "KEYCODE_VOLUME_UP",
	"volume_down":        "KEYCODE_VOLUME_DOWN",
	"volumedown":         "KEYCODE_VOLUME_DOWN",
	"mute":               "KEYCODE_VOLUME_MUTE",
	"page_up":            "KEYCODE_PAGE_UP",
	"page_down":          "KEYCODE_PAGE_DOWN",
	"move_home":          "KEYCODE_MOVE_HOME",
	"move_end":           "KEYCODE_MOVE_END",
	"keycode_back":       "KEYCODE_BACK",
	"keycode_home":       "KEYCODE_HOME",
	"keycode_app_switch": "KEYCODE_APP_SWITCH",
	"keycode_enter":      "KEYCODE_ENTER",
	"keycode_del":        "KEYCODE_DEL",
	"keycode_tab":        "KEYCODE_TAB",
	"keycode_escape":     "KEYCODE_ESCAPE",
	"keycode_space":      "KEYCODE_SPACE",
	"keycode_dpad_up":    "KEYCODE_DPAD_UP",
	"keycode_dpad_down":  "KEYCODE_DPAD_DOWN",
	"keycode_dpad_left":  "KEYCODE_DPAD_LEFT",
	"keycode_dpad_right": "KEYCODE_DPAD_RIGHT",
}

func keyCodeFor(raw string) (string, bool) {
	key := strings.ToLower(strings.TrimSpace(raw))
	if key == "" {
		return "", false
	}
	if code, ok := keyAllowlist[key]; ok {
		return code, true
	}
	return "", false
}

func (s *session) bounds() (int, int) {
	w, h := s.width, s.height
	if w <= 0 {
		w = 720
	}
	if h <= 0 {
		h = 1280
	}
	return w, h
}

func validatePoint(x, y, w, h int) error {
	if x < 0 || y < 0 || x >= w || y >= h {
		return apperr.BadRequest("touch coordinates (%d,%d) are outside the %dx%d screen", x, y, w, h)
	}
	return nil
}

func validateTextInput(text string) error {
	if text == "" {
		return apperr.BadRequest("text is required")
	}
	if len(text) > 2000 {
		return apperr.BadRequest("text is too long (max 2000 characters)")
	}
	if !utf8.ValidString(text) {
		return apperr.BadRequest("text must be valid UTF-8")
	}
	for _, r := range text {
		if r < 0x20 || r > 0x7e {
			return apperr.BadRequest("Android text input supports printable ASCII characters only")
		}
	}
	return nil
}

func escapeAndroidInputText(text string) string {
	text = strings.ReplaceAll(text, " ", "%s")
	return strings.ReplaceAll(text, "'", `'\''`)
}

func (m *Manager) Input(projectID, token string, in Input) error {
	s, info, serial, err := m.runningEmulator(projectID, token)
	if err != nil {
		return err
	}
	typ := strings.ToLower(strings.TrimSpace(in.Type))
	s.mu.Lock()
	w, h := s.bounds()
	rotation := s.rotation
	sCtx := s.ctx
	s.mu.Unlock()
	remote := ""
	switch typ {
	case "tap":
		if err := validatePoint(in.X, in.Y, w, h); err != nil {
			return err
		}
		remote = fmt.Sprintf("input tap %d %d", in.X, in.Y)
	case "swipe":
		if err := validatePoint(in.X, in.Y, w, h); err != nil {
			return err
		}
		if err := validatePoint(in.X2, in.Y2, w, h); err != nil {
			return err
		}
		duration := in.DurationMS
		if duration == 0 {
			duration = 300
		}
		if duration < 1 || duration > 10000 {
			return apperr.BadRequest("swipe duration must be between 1 and 10000 ms")
		}
		remote = fmt.Sprintf("input swipe %d %d %d %d %d", in.X, in.Y, in.X2, in.Y2, duration)
	case "text":
		if err := validateTextInput(in.Text); err != nil {
			return err
		}
		remote = "input text '" + escapeAndroidInputText(in.Text) + "'"
	case "key":
		code, ok := keyCodeFor(in.Key)
		if !ok {
			return apperr.BadRequest("unsupported key %q; use back, home, recents, enter, del, tab, escape, space, up/down/left/right, power, volume_up/down", in.Key)
		}
		remote = "input keyevent " + code
	case "back":
		remote = "input keyevent KEYCODE_BACK"
	case "home":
		remote = "input keyevent KEYCODE_HOME"
	case "recents", "recent":
		remote = "input keyevent KEYCODE_APP_SWITCH"
	case "rotate":
		next := (rotation + 1) % 4
		if in.Rotation != nil {
			next = *in.Rotation
		}
		if next < 0 || next > 3 {
			return apperr.BadRequest("rotation must be between 0 and 3")
		}
		remote = fmt.Sprintf("settings put system accelerometer_rotation 0; settings put system user_rotation %d; wm user-rotation lock %d >/dev/null 2>&1 || true", next, next)
		out, err := m.runADB(sCtx, 20*time.Second, info, "-s", serial, "shell", remote)
		if err != nil {
			if sCtx.Err() != nil {
				return apperr.Conflict("Android preview session is no longer active")
			}
			return apperr.BadRequest("failed to rotate Android display: %v%s", err, formatTail(out, 500))
		}
		s.mu.Lock()
		if (rotation % 2) != (next % 2) {
			s.width, s.height = s.height, s.width
		}
		s.rotation = next
		s.lastActive = time.Now()
		s.mu.Unlock()
		return nil
	default:
		return apperr.BadRequest("unsupported input type %q (use tap, swipe, text, key, back, home, recents, rotate)", in.Type)
	}
	if _, err := m.runADB(sCtx, 25*time.Second, info, "-s", serial, "shell", remote); err != nil {
		if sCtx.Err() != nil {
			return apperr.Conflict("Android preview session is no longer active")
		}
		return apperr.BadRequest("Android input failed: %v", err)
	}
	s.mu.Lock()
	s.lastActive = time.Now()
	s.mu.Unlock()
	return nil
}
