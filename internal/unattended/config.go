package unattended

import (
	"bytes"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ybbapp/mypeless/internal/buildinfo"
)

const (
	// FlagDaemon starts the root launchd daemon process.
	FlagDaemon = "--unattended-daemon"
	// FlagAgent starts the LoginWindow/Aqua session agent process.
	FlagAgent = "--unattended-agent"

	defaultLaunchDaemonsDir = "/Library/LaunchDaemons"
	defaultLaunchAgentsDir  = "/Library/LaunchAgents"
	defaultAppSupportDir    = "/Library/Application Support"
	defaultRemotePort       = 19421
)

var (
	// ErrCanceled is returned when the user dismisses the macOS administrator authorization dialog.
	ErrCanceled = errors.New("administrator authorization canceled")
	// ErrUnsupported is returned on non-macOS platforms.
	ErrUnsupported = errors.New("unattended service is only supported on macOS")
	// ErrInvalidBinary is returned when an application binary path is empty, relative, or unsafe.
	ErrInvalidBinary = errors.New("invalid application binary path")
)

// Config controls launchd labels, plist locations, and the shared coordination directory.
// Leaving fields empty resolves defaults from buildinfo (keeping stable and beta isolated).
type Config struct {
	BundleID         string
	DataDirName      string
	LaunchDaemonsDir string
	LaunchAgentsDir  string
	SharedDir        string
	BinaryPath       string
}

// DefaultConfig returns the channel-isolated configuration for the running build.
func DefaultConfig() Config {
	dataDir := sanitizeSegment(buildinfo.DataDirName, "Mypeless")
	bundleID := sanitizeSegment(buildinfo.BundleID, "dev.ybbapp.mypeless")
	return Config{
		BundleID:         bundleID,
		DataDirName:      dataDir,
		LaunchDaemonsDir: defaultLaunchDaemonsDir,
		LaunchAgentsDir:  defaultLaunchAgentsDir,
		SharedDir:        filepath.Join(defaultAppSupportDir, dataDir, "unattended"),
	}
}

func (c Config) normalized() Config {
	def := DefaultConfig()
	if strings.TrimSpace(c.BundleID) == "" {
		c.BundleID = def.BundleID
	}
	if strings.TrimSpace(c.DataDirName) == "" {
		c.DataDirName = def.DataDirName
	}
	if strings.TrimSpace(c.LaunchDaemonsDir) == "" {
		c.LaunchDaemonsDir = def.LaunchDaemonsDir
	}
	if strings.TrimSpace(c.LaunchAgentsDir) == "" {
		c.LaunchAgentsDir = def.LaunchAgentsDir
	}
	if strings.TrimSpace(c.SharedDir) == "" {
		c.SharedDir = filepath.Join(defaultAppSupportDir, c.DataDirName, "unattended")
	}
	return c
}

func sanitizeSegment(v, fallback string) string {
	s := strings.TrimSpace(v)
	if s == "" || strings.ContainsAny(s, "/\\\x00\r\n") {
		return fallback
	}
	return s
}

// DaemonLabel returns the system LaunchDaemon label (isolated per BundleID).
func (c Config) DaemonLabel() string {
	return c.normalized().BundleID + ".unattended.daemon"
}

// AgentLabel returns the global LaunchAgent label (isolated per BundleID).
func (c Config) AgentLabel() string {
	return c.normalized().BundleID + ".unattended.agent"
}

// DaemonPlistPath returns the full path of the LaunchDaemon plist.
func (c Config) DaemonPlistPath() string {
	n := c.normalized()
	return filepath.Join(n.LaunchDaemonsDir, n.DaemonLabel()+".plist")
}

// AgentPlistPath returns the full path of the LaunchAgent plist.
func (c Config) AgentPlistPath() string {
	n := c.normalized()
	return filepath.Join(n.LaunchAgentsDir, n.AgentLabel()+".plist")
}

// SharedLogDir returns the directory for daemon and agent logs.
func (c Config) SharedLogDir() string {
	return filepath.Join(c.normalized().SharedDir, "logs")
}

// SharedLeasePath returns the path to the active desktop GUI lease file.
func (c Config) SharedLeasePath() string {
	return filepath.Join(c.normalized().SharedDir, "gui-lease.json")
}

// SharedApprovedDevicesPath returns the path to the synced approved-devices snapshot.
func (c Config) SharedApprovedDevicesPath() string {
	return filepath.Join(c.normalized().SharedDir, "approved-devices.json")
}

// SharedAgentStatePath returns the path to the agent heartbeat state file.
func (c Config) SharedAgentStatePath() string {
	return filepath.Join(c.normalized().SharedDir, "agent-state.json")
}

// SharedDaemonStatePath returns the path to the daemon heartbeat state file.
func (c Config) SharedDaemonStatePath() string {
	return filepath.Join(c.normalized().SharedDir, "daemon-state.json")
}

// IsInstalled reports whether both launchd plists currently exist on disk.
// It performs only unprivileged stat calls.
func (c Config) IsInstalled() bool {
	return fileExists(c.DaemonPlistPath()) && fileExists(c.AgentPlistPath())
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// ValidateBinaryPath ensures appBinaryPath is a clean absolute path without control characters.
func ValidateBinaryPath(path string) (string, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" || strings.ContainsAny(trimmed, "\x00\r\n") {
		return "", ErrInvalidBinary
	}
	if !strings.HasPrefix(trimmed, "/") {
		return "", ErrInvalidBinary
	}
	cleaned := filepath.Clean(trimmed)
	if cleaned == "/" || cleaned == "." {
		return "", ErrInvalidBinary
	}
	return cleaned, nil
}

// DaemonPlist generates the launchd plist XML for the root daemon.
func (c Config) DaemonPlist(appBinaryPath string) ([]byte, error) {
	bin, err := ValidateBinaryPath(appBinaryPath)
	if err != nil {
		return nil, err
	}
	n := c.normalized()
	outLog := filepath.Join(n.SharedLogDir(), "daemon.out.log")
	errLog := filepath.Join(n.SharedLogDir(), "daemon.err.log")

	var b strings.Builder
	writePlistHeader(&b)
	writeDictKeyString(&b, 1, "Label", n.DaemonLabel())
	writeIndent(&b, 1)
	b.WriteString("<key>ProgramArguments</key>\n")
	writeStringArray(&b, 1, []string{bin, FlagDaemon})
	writeDictKeyBool(&b, 1, "RunAtLoad", true)
	writeDictKeyBool(&b, 1, "KeepAlive", true)
	writeDictKeyString(&b, 1, "StandardOutPath", outLog)
	writeDictKeyString(&b, 1, "StandardErrorPath", errLog)
	writePlistFooter(&b)
	return []byte(b.String()), nil
}

// AgentPlist generates the launchd plist XML for the LoginWindow + Aqua agent.
// Layout follows the proven macOS architecture used by RustDesk:
// LimitLoadToSessionType = [LoginWindow, Aqua], ProcessType = Interactive,
// RunAtLoad = true, KeepAlive = { SuccessfulExit: false }.
func (c Config) AgentPlist(appBinaryPath string) ([]byte, error) {
	bin, err := ValidateBinaryPath(appBinaryPath)
	if err != nil {
		return nil, err
	}
	n := c.normalized()
	outLog := filepath.Join(n.SharedLogDir(), "agent.out.log")
	errLog := filepath.Join(n.SharedLogDir(), "agent.err.log")

	var b strings.Builder
	writePlistHeader(&b)
	writeDictKeyString(&b, 1, "Label", n.AgentLabel())
	writeIndent(&b, 1)
	b.WriteString("<key>LimitLoadToSessionType</key>\n")
	writeStringArray(&b, 1, []string{"LoginWindow", "Aqua"})
	writeDictKeyString(&b, 1, "ProcessType", "Interactive")
	writeIndent(&b, 1)
	b.WriteString("<key>ProgramArguments</key>\n")
	writeStringArray(&b, 1, []string{bin, FlagAgent})
	writeDictKeyBool(&b, 1, "RunAtLoad", true)
	writeIndent(&b, 1)
	b.WriteString("<key>KeepAlive</key>\n")
	writeIndent(&b, 1)
	b.WriteString("<dict>\n")
	writeDictKeyBool(&b, 2, "SuccessfulExit", false)
	writeIndent(&b, 1)
	b.WriteString("</dict>\n")
	writeDictKeyString(&b, 1, "StandardOutPath", outLog)
	writeDictKeyString(&b, 1, "StandardErrorPath", errLog)
	writePlistFooter(&b)
	return []byte(b.String()), nil
}

func writePlistHeader(b *strings.Builder) {
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	b.WriteString(`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">` + "\n")
	b.WriteString(`<plist version="1.0">` + "\n")
	b.WriteString("<dict>\n")
}

func writePlistFooter(b *strings.Builder) {
	b.WriteString("</dict>\n")
	b.WriteString("</plist>\n")
}

func writeIndent(b *strings.Builder, level int) {
	for range level {
		b.WriteByte('\t')
	}
}

func writeDictKeyString(b *strings.Builder, level int, key, val string) {
	writeIndent(b, level)
	b.WriteString("<key>")
	_ = xml.EscapeText(b, []byte(key))
	b.WriteString("</key>\n")
	writeIndent(b, level)
	b.WriteString("<string>")
	_ = xml.EscapeText(b, []byte(val))
	b.WriteString("</string>\n")
}

func writeDictKeyBool(b *strings.Builder, level int, key string, val bool) {
	writeIndent(b, level)
	b.WriteString("<key>")
	_ = xml.EscapeText(b, []byte(key))
	b.WriteString("</key>\n")
	writeIndent(b, level)
	if val {
		b.WriteString("<true/>\n")
	} else {
		b.WriteString("<false/>\n")
	}
}

func writeStringArray(b *strings.Builder, level int, vals []string) {
	writeIndent(b, level)
	b.WriteString("<array>\n")
	for _, v := range vals {
		writeIndent(b, level+1)
		b.WriteString("<string>")
		_ = xml.EscapeText(b, []byte(v))
		b.WriteString("</string>\n")
	}
	writeIndent(b, level)
	b.WriteString("</array>\n")
}

// ParseProgramBinary extracts the first entry in ProgramArguments from a launchd plist.
func ParseProgramBinary(plistData []byte) string {
	dec := xml.NewDecoder(bytes.NewReader(plistData))
	var (
		depth       int
		inKey       bool
		lastKey     string
		expectArray bool
		inProgArray bool
		arrayDepth  int
		inString    bool
		strBuf      strings.Builder
	)
	for {
		tok, err := dec.Token()
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return ""
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			switch t.Name.Local {
			case "key":
				if depth == 3 {
					inKey = true
					strBuf.Reset()
				}
			case "array":
				if expectArray {
					inProgArray = true
					arrayDepth = depth
					expectArray = false
				}
			case "string":
				if inProgArray && depth == arrayDepth+1 {
					inString = true
					strBuf.Reset()
				}
			default:
				if expectArray {
					expectArray = false
				}
			}
		case xml.CharData:
			if inKey || inString {
				strBuf.Write(t)
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "key":
				if inKey {
					lastKey = strings.TrimSpace(strBuf.String())
					expectArray = lastKey == "ProgramArguments"
					inKey = false
				}
			case "string":
				if inString {
					return strings.TrimSpace(strBuf.String())
				}
			case "array":
				if inProgArray && depth == arrayDepth {
					inProgArray = false
				}
			}
			depth--
		}
	}
	return ""
}

// BuildInstallScript returns a safe POSIX shell script suitable for running as root
// via osascript administrator privileges. Plist contents are base64-encoded to prevent
// any shell-escaping hazards with arbitrary paths or special characters.
func (c Config) BuildInstallScript(appBinaryPath string) (string, error) {
	daemonPlist, err := c.DaemonPlist(appBinaryPath)
	if err != nil {
		return "", err
	}
	agentPlist, err := c.AgentPlist(appBinaryPath)
	if err != nil {
		return "", err
	}
	n := c.normalized()
	daemonPath := n.DaemonPlistPath()
	agentPath := n.AgentPlistPath()
	daemonTarget := "system/" + n.DaemonLabel()
	daemonB64 := base64.StdEncoding.EncodeToString(daemonPlist)
	agentB64 := base64.StdEncoding.EncodeToString(agentPlist)

	lines := []string{
		"set -eu",
		fmt.Sprintf("install -d -o root -g wheel -m 0755 %s %s", shellQuote(n.LaunchDaemonsDir), shellQuote(n.LaunchAgentsDir)),
		fmt.Sprintf("install -d -o root -g staff -m 1770 %s %s", shellQuote(n.SharedDir), shellQuote(n.SharedLogDir())),
		writeAtomicBase64Cmd(daemonPath, daemonB64),
		writeAtomicBase64Cmd(agentPath, agentB64),
		fmt.Sprintf("launchctl bootout %s >/dev/null 2>&1 || true", shellQuote(daemonTarget)),
		fmt.Sprintf("launchctl bootstrap system %s", shellQuote(daemonPath)),
	}
	return strings.Join(lines, " && "), nil
}

func writeAtomicBase64Cmd(destPath, b64 string) string {
	tmpPath := destPath + ".tmp.$$"
	return fmt.Sprintf(
		"printf '%%s' %s | /usr/bin/base64 -d > %s && chown root:wheel %s && chmod 0644 %s && mv -f %s %s",
		shellQuote(b64),
		shellQuote(tmpPath),
		shellQuote(tmpPath),
		shellQuote(tmpPath),
		shellQuote(tmpPath),
		shellQuote(destPath),
	)
}

// BuildUninstallScript returns a safe POSIX shell script that unloads the daemon,
// removes both plists, and removes runtime lease/lock/state files.
func (c Config) BuildUninstallScript() (string, error) {
	n := c.normalized()
	daemonPath := n.DaemonPlistPath()
	agentPath := n.AgentPlistPath()
	daemonTarget := "system/" + n.DaemonLabel()

	lines := []string{
		fmt.Sprintf("launchctl bootout %s >/dev/null 2>&1 || true", shellQuote(daemonTarget)),
		fmt.Sprintf("rm -f %s %s", shellQuote(daemonPath), shellQuote(agentPath)),
		fmt.Sprintf("rm -f %s %s %s %s",
			shellQuote(n.SharedLeasePath()),
			shellQuote(n.SharedApprovedDevicesPath()),
			shellQuote(n.SharedAgentStatePath()),
			shellQuote(n.SharedDaemonStatePath()),
		),
	}
	return strings.Join(lines, "; "), nil
}

// WrapOsascript wraps a shell command inside AppleScript's native administrator prompt.
func WrapOsascript(shellScript string) string {
	escaped := strings.ReplaceAll(shellScript, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `"`, `\"`)
	return `do shell script "` + escaped + `" with administrator privileges`
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// parseDaemonRunning inspects `launchctl print system/<label>` output.
func parseDaemonRunning(output string) bool {
	for _, line := range strings.Split(output, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "state = ") {
			state := strings.TrimSpace(strings.TrimPrefix(trimmed, "state = "))
			return strings.EqualFold(state, "running")
		}
		if strings.HasPrefix(trimmed, "pid = ") {
			if pid, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(trimmed, "pid = "))); err == nil && pid > 0 {
				return true
			}
		}
	}
	return false
}
