package android

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

func (m *Manager) toolInput(ctx context.Context, opts ToolOptions) ToolOutcome {
	action := strings.ToLower(strings.TrimSpace(toolStrAny(opts.Args, "action", "type", "kind")))
	if action == "" {
		return failOut("android_input requires an action: tap, long_press, swipe, scroll, drag, pinch, text, clear_text, key, back, home, recents or rotate")
	}
	if action == "input" {
		action = strings.ToLower(strings.TrimSpace(toolStrAny(opts.Args, "type", "kind")))
	}
	if action == "recent" {
		action = "recents"
	}
	var message string
	err := m.withToolDevice(opts.ProjectID, opts.ProjectPath, opts.RunID, func(callCtx context.Context, s *session, info sdkInfo, serial string) error {
		if action == "clear_text" {
			if err := m.clearTextDevice(callCtx, s, info, serial); err != nil {
				return fmt.Errorf("Android clear_text failed: %w", err)
			}
			message = "Android input sent: clear_text"
			return nil
		}
		if action == "pinch" {
			if err := m.pinchDevice(callCtx, s, info, serial, opts.Args); err != nil {
				return err
			}
			message = "Android input sent: pinch"
			return nil
		}
		in, err := m.buildInput(callCtx, s, info, serial, action, opts.Args)
		if err != nil {
			return err
		}
		if err := m.Input(opts.ProjectID, s.token, in); err != nil {
			return err
		}
		message = "Android input sent: " + action
		if action == "rotate" {
			s.mu.Lock()
			msg := fmt.Sprintf("Android display rotated to rotation %d (%dx%d).", s.rotation, s.width, s.height)
			s.mu.Unlock()
			message = msg
		}
		if action == "text" && toolBool(opts.Args, "submit", false) {
			if err := m.Input(opts.ProjectID, s.token, Input{Type: "key", Key: "enter"}); err != nil {
				return fmt.Errorf("text sent, but pressing enter failed: %w", err)
			}
			message += " (submitted with Enter)"
		}
		return nil
	})
	if err != nil {
		return failOut("%v", err)
	}
	return okOut(message)
}

func (m *Manager) clearTextDevice(ctx context.Context, s *session, info sdkInfo, serial string) error {
	cmd := "if input keycombination 113 29 >/dev/null 2>&1; then input keyevent KEYCODE_DEL; else input keyevent KEYCODE_MOVE_END; i=0; while [ $i -lt 120 ]; do input keyevent KEYCODE_DEL; i=$((i+1)); done; fi"
	if _, err := m.runDeviceADB(ctx, 45*time.Second, info, serial, "shell", cmd); err != nil {
		return err
	}
	s.mu.Lock()
	s.lastActive = time.Now()
	s.mu.Unlock()
	return nil
}

func (m *Manager) buildInput(ctx context.Context, s *session, info sdkInfo, serial, action string, args map[string]any) (Input, error) {
	w, h, rotation := screenBounds(s)
	x := toolInt(args, "x", -1)
	y := toolInt(args, "y", -1)
	duration := toolInt(args, "duration_ms", toolInt(args, "durationMs", 0))
	in := Input{Type: action}
	switch action {
	case "tap":
		if x < 0 || y < 0 {
			return in, fmt.Errorf("tap requires x and y coordinates")
		}
		in.X, in.Y = x, y
	case "long_press", "longpress", "press":
		if x < 0 || y < 0 {
			return in, fmt.Errorf("long_press requires x and y coordinates")
		}
		if duration <= 0 {
			duration = 700
		}
		if duration < 1 || duration > 10000 {
			return in, fmt.Errorf("long_press duration must be between 1 and 10000 ms")
		}
		in.Type = "swipe"
		in.X, in.Y, in.X2, in.Y2 = x, y, x, y
		in.DurationMS = duration
	case "swipe":
		if x < 0 || y < 0 || x > w || y > h {
			return in, fmt.Errorf("swipe requires x, y, x2 and y2 coordinates")
		}
		in.X = x
		in.Y = y
		in.X2 = toolInt(args, "x2", -1)
		in.Y2 = toolInt(args, "y2", -1)
		in.DurationMS = duration
	case "drag", "drag_and_drop", "draganddrop":
		if x < 0 || y < 0 {
			return in, fmt.Errorf("drag requires x, y, x2 and y2 coordinates")
		}
		in.Type = "swipe"
		in.X = x
		in.Y = y
		in.X2 = toolInt(args, "x2", -1)
		in.Y2 = toolInt(args, "y2", -1)
		if duration <= 0 {
			duration = 800
		}
		in.DurationMS = duration
	case "scroll":
		direction := strings.ToLower(toolStrAny(args, "direction", "dir"))
		if direction == "" {
			direction = "down"
		}
		if duration <= 0 {
			duration = 300
		}
		cx, cy := x, y
		if cx < 0 {
			cx = w / 2
		}
		if cy < 0 {
			cy = h / 2
		}
		distance := toolInt(args, "distance", 0)
		var x1, y1, x2, y2 int
		switch direction {
		case "down", "up":
			if distance <= 0 {
				distance = int(float64(h) * 0.6)
			}
			if distance < 1 {
				distance = 1
			}
			if distance > h-1 {
				distance = h - 1
			}
			half := distance / 2
			if direction == "down" {
				// Finger moves up to reveal lower content.
				y1, y2 = clampInt(cy+half, 0, h-1), clampInt(cy-half, 0, h-1)
			} else {
				y1, y2 = clampInt(cy-half, 0, h-1), clampInt(cy+half, 0, h-1)
			}
			x1, x2 = clampInt(cx, 0, w-1), clampInt(cx, 0, w-1)
		case "right", "left":
			if distance <= 0 {
				distance = int(float64(w) * 0.6)
			}
			if distance < 1 {
				distance = 1
			}
			if distance > w-1 {
				distance = w - 1
			}
			half := distance / 2
			if direction == "right" {
				// Finger moves left to reveal content to the right.
				x1, x2 = clampInt(cx+half, 0, w-1), clampInt(cx-half, 0, w-1)
			} else {
				x1, x2 = clampInt(cx-half, 0, w-1), clampInt(cx+half, 0, w-1)
			}
			y1, y2 = clampInt(cy, 0, h-1), clampInt(cy, 0, h-1)
		default:
			return in, fmt.Errorf("unsupported scroll direction %q (use up, down, left or right)", direction)
		}
		in.Type = "swipe"
		in.X, in.Y, in.X2, in.Y2 = x1, y1, x2, y2
		in.DurationMS = duration
	case "text":
		in.Text = toolStr(args, "text")
		if in.Text == "" {
			if raw, ok := args["text"].(string); ok {
				in.Text = raw
			}
		}
		if err := validateTextInput(in.Text); err != nil {
			return in, err
		}
	case "key":
		in.Key = toolStr(args, "key")
	case "back", "home", "recents", "rotate":
		if action == "rotate" {
			if _, ok := args["rotation"]; ok {
				rot := toolInt(args, "rotation", 0)
				in.Rotation = &rot
			}
		}
	default:
		return in, fmt.Errorf("unsupported android_input action %q", action)
	}
	_ = rotation
	return in, nil
}

func clampInt(value, min, max int) int {
	if value < min {
		return min
	}
	if value > max {
		return max
	}
	return value
}

// touchDevice describes an input device discovered by `getevent -pl`.
type touchDevice struct {
	Path string
	Name string
	MinX int
	MaxX int
	MinY int
	MaxY int
}

var (
	geteventDeviceRe = regexp.MustCompile(`add device \d+:\s*(/dev/input/event\d+)`)
	geteventNameRe   = regexp.MustCompile(`name:\s*"([^"]*)"`)
	geteventRangeRe  = regexp.MustCompile(`(?i)(ABS_MT_POSITION_X|ABS_MT_POSITION_Y|\b0035\b|\b0036\b).*min\s+(-?\d+).*max\s+(-?\d+)`)
)

func parseTouchDevices(out string) []touchDevice {
	var devices []touchDevice
	var current *touchDevice
	for _, raw := range strings.Split(out, "\n") {
		line := strings.TrimSpace(raw)
		if match := geteventDeviceRe.FindStringSubmatch(line); match != nil {
			devices = append(devices, touchDevice{Path: match[1], MaxX: 32767, MaxY: 32767})
			current = &devices[len(devices)-1]
			continue
		}
		if current == nil {
			continue
		}
		if match := geteventNameRe.FindStringSubmatch(line); match != nil {
			current.Name = match[1]
			continue
		}
		if match := geteventRangeRe.FindStringSubmatch(line); match != nil {
			min, errMin := strconv.Atoi(match[2])
			max, errMax := strconv.Atoi(match[3])
			if errMin == nil && errMax == nil && max > min {
				if strings.Contains(strings.ToUpper(match[1]), "X") || match[1] == "0035" {
					current.MinX, current.MaxX = min, max
				} else {
					current.MinY, current.MaxY = min, max
				}
			}
		}
	}
	return devices
}

func chooseTouchDevice(devices []touchDevice) (touchDevice, bool) {
	for _, nameHint := range []string{"multi_touch", "touchscreen", "touch"} {
		for _, dev := range devices {
			if strings.Contains(strings.ToLower(dev.Name), nameHint) {
				return dev, true
			}
		}
	}
	if len(devices) > 0 {
		return devices[0], true
	}
	return touchDevice{}, false
}

func mapRaw(value, screenMax, rawMin, rawMax int) int {
	if screenMax <= 0 {
		screenMax = 1
	}
	if value < 0 {
		value = 0
	}
	if value > screenMax-1 {
		value = screenMax - 1
	}
	if rawMax <= rawMin {
		rawMax = rawMin + 32767
	}
	if screenMax <= 1 {
		return rawMin
	}
	return rawMin + int(float64(value)*float64(rawMax-rawMin)/float64(screenMax-1))
}

func (m *Manager) pinchDevice(ctx context.Context, s *session, info sdkInfo, serial string, args map[string]any) error {
	w, h, _ := screenBounds(s)
	cx := toolInt(args, "center_x", toolInt(args, "x", w/2))
	cy := toolInt(args, "center_y", toolInt(args, "y", h/2))
	cx = clampInt(cx, 0, w-1)
	cy = clampInt(cy, 0, h-1)
	direction := strings.ToLower(toolStrAny(args, "direction", "scale"))
	if direction == "" {
		direction = "out"
	}
	if direction == "zoom_in" || direction == "open" || direction == "spread" {
		direction = "out"
	}
	if direction == "zoom_out" || direction == "close" {
		direction = "in"
	}
	if direction != "out" && direction != "in" {
		return fmt.Errorf("pinch direction must be in or out")
	}
	radius := toolInt(args, "radius", int(float64(minInt(w, h))*0.3))
	if radius < 10 {
		radius = 10
	}
	maxRadius := maxInt(10, int(float64(minInt(w, h))*0.45))
	if radius > maxRadius {
		radius = maxRadius
	}
	near := int(float64(radius) * 0.25)
	if near < 4 {
		near = 4
	}
	startR, endR := near, radius
	if direction == "in" {
		startR, endR = radius, near
	}
	steps := toolInt(args, "steps", 10)
	if steps < 2 {
		steps = 2
	}
	if steps > 30 {
		steps = 30
	}
	getEvent, err := m.runDeviceADB(ctx, 15*time.Second, info, serial, "shell", "getevent", "-pl")
	if err != nil {
		return fmt.Errorf("cannot inspect Android input devices for pinch: %w", err)
	}
	dev, ok := chooseTouchDevice(parseTouchDevices(getEvent))
	if !ok {
		return fmt.Errorf("no touchscreen input device was found; pinch requires a touchscreen input device")
	}
	rawX := func(v int) int { return mapRaw(clampInt(v, 0, w-1), w, dev.MinX, dev.MaxX) }
	rawY := func(v int) int { return mapRaw(clampInt(v, 0, h-1), h, dev.MinY, dev.MaxY) }

	var commands []string
	emit := func(evType, code, value int) {
		commands = append(commands, fmt.Sprintf("sendevent %s %d %d %d", dev.Path, evType, code, value))
	}
	// Protocol B multi-touch: EV_ABS=3, EV_KEY=1, EV_SYN=0.
	// ABS_MT_SLOT=0x2f, ABS_MT_TOUCH_MAJOR=0x30, ABS_MT_POSITION_X=0x35,
	// ABS_MT_POSITION_Y=0x36, ABS_MT_TRACKING_ID=0x39, ABS_MT_PRESSURE=0x3a,
	// BTN_TOUCH=0x14a.
	down := func(slot, id, x, y int) {
		emit(3, 0x2f, slot)
		emit(3, 0x39, id)
		emit(3, 0x30, 5)
		emit(3, 0x35, x)
		emit(3, 0x36, y)
		emit(3, 0x3a, 50)
	}
	move := func(slot, x, y int) {
		emit(3, 0x2f, slot)
		emit(3, 0x35, x)
		emit(3, 0x36, y)
	}
	up := func(slot int) {
		emit(3, 0x2f, slot)
		emit(3, 0x39, -1)
	}
	for step := 0; step <= steps; step++ {
		t := float64(step) / float64(steps)
		r := float64(startR) + (float64(endR)-float64(startR))*t
		ri := int(r + 0.5)
		x1 := rawX(cx - ri)
		y1 := rawY(cy)
		x2 := rawX(cx + ri)
		y2 := rawY(cy)
		if step == 0 {
			down(0, 100, x1, y1)
			down(1, 101, x2, y2)
			emit(1, 0x14a, 1)
			emit(0, 0, 0)
		} else {
			move(0, x1, y1)
			move(1, x2, y2)
			emit(0, 0, 0)
		}
	}
	up(0)
	up(1)
	emit(1, 0x14a, 0)
	emit(0, 0, 0)
	script := strings.Join(commands, "; ")
	if _, err := m.runDeviceADB(ctx, 30*time.Second, info, serial, "shell", script); err != nil {
		// Some userdebug emulator images allow root via su; retry once.
		quoted, qerr := shellQuoteSimple(script)
		if qerr != nil {
			return fmt.Errorf("pinch gesture failed: %w", err)
		}
		if _, rootErr := m.runDeviceADB(ctx, 30*time.Second, info, serial, "shell", "su", "0", "sh", "-c", quoted); rootErr != nil {
			return fmt.Errorf("pinch gesture failed (sendevent needs input-device access): %v", err)
		}
	}
	s.mu.Lock()
	s.lastActive = time.Now()
	s.mu.Unlock()
	return nil
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
