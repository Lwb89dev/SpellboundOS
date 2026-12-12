//go:build linux

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultSysNetDir     = "/sys/class/net"
	defaultResolvConf    = "/etc/resolv.conf"
	defaultWPACtrlDir    = "/run/wpa_supplicant"
	fallbackWPACtrlDir   = "/var/run/wpa_supplicant"
	wifiProfilesFileName = "wifi.json"
)

// InterfaceInfo describes a single Linux network interface.
type InterfaceInfo struct {
	Name      string   `json:"name"`
	Up        bool     `json:"up"`
	Wireless  bool     `json:"wireless"`
	OperState string   `json:"operstate,omitempty"`
	Addrs     []string `json:"addrs,omitempty"`
}

// NetworkSnapshot captures current OS network readiness and DNS configuration.
type NetworkSnapshot struct {
	Online      bool            `json:"online"`
	WifiIface   string          `json:"wifi_iface,omitempty"`
	Interfaces  []InterfaceInfo `json:"interfaces,omitempty"`
	Nameservers []string        `json:"nameservers,omitempty"`
	SavedSSIDs  []string        `json:"saved_ssids,omitempty"`
}

// WiFiNetwork represents one access point returned by wpa_supplicant SCAN_RESULTS.
type WiFiNetwork struct {
	BSSID    string `json:"bssid"`
	FreqMHz  int    `json:"freq_mhz"`
	SignalDB int    `json:"signal_dbm"`
	Flags    string `json:"flags"`
	SSID     string `json:"ssid"`
}

// SavedWiFiProfile stores private Wi-Fi credentials on the watch (0600).
type SavedWiFiProfile struct {
	SSID string `json:"ssid"`
	PSK  string `json:"psk,omitempty"`
}

func readNameservers(path string) []string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []string
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) >= 2 && fields[0] == "nameserver" {
			out = append(out, fields[1])
		}
	}
	return out
}

func inspectNetwork(sysNetDir, resolvPath string) NetworkSnapshot {
	if sysNetDir == "" {
		sysNetDir = defaultSysNetDir
	}
	if resolvPath == "" {
		resolvPath = defaultResolvConf
	}
	snap := NetworkSnapshot{
		Nameservers: readNameservers(resolvPath),
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		return snap
	}
	for _, iface := range ifaces {
		info := InterfaceInfo{
			Name:      iface.Name,
			Up:        iface.Flags&net.FlagUp != 0,
			OperState: readAttribute(filepath.Join(sysNetDir, iface.Name), "operstate"),
		}
		if _, err := os.Stat(filepath.Join(sysNetDir, iface.Name, "wireless")); err == nil {
			info.Wireless = true
			if snap.WifiIface == "" {
				snap.WifiIface = iface.Name
			}
		}
		addrs, _ := iface.Addrs()
		for _, a := range addrs {
			info.Addrs = append(info.Addrs, a.String())
			if iface.Flags&net.FlagLoopback == 0 && info.Up {
				if ipNet, ok := a.(*net.IPNet); ok && ipNet.IP.IsGlobalUnicast() {
					snap.Online = true
				}
			}
		}
		snap.Interfaces = append(snap.Interfaces, info)
	}
	sort.Slice(snap.Interfaces, func(i, j int) bool { return snap.Interfaces[i].Name < snap.Interfaces[j].Name })
	return snap
}

// WPAClient speaks the native wpa_supplicant Unix datagram control interface without external binaries.
type WPAClient struct {
	ctrlPath string
	timeout  time.Duration
}

func newWPAClient(ctrlPath string) *WPAClient {
	return &WPAClient{ctrlPath: ctrlPath, timeout: 3 * time.Second}
}

func (w *WPAClient) Command(cmd string) (string, error) {
	if w.ctrlPath == "" {
		return "", errors.New("wpa_supplicant control socket not configured")
	}
	localDir := filepath.Dir(w.ctrlPath)
	if _, err := os.Stat(localDir); err != nil {
		localDir = os.TempDir()
	}
	localPath := filepath.Join(os.TempDir(), fmt.Sprintf("spellbound-wpa-%d-%d.sock", os.Getpid(), time.Now().UnixNano()))
	_ = os.Remove(localPath)
	defer os.Remove(localPath)

	laddr := &net.UnixAddr{Name: localPath, Net: "unixgram"}
	raddr := &net.UnixAddr{Name: w.ctrlPath, Net: "unixgram"}
	conn, err := net.DialUnix("unixgram", laddr, raddr)
	if err != nil {
		return "", fmt.Errorf("wpa_supplicant dial %s: %w", w.ctrlPath, err)
	}
	defer conn.Close()
	_ = os.Chmod(localPath, 0o600)
	_ = conn.SetDeadline(time.Now().Add(w.timeout))

	if _, err := conn.Write([]byte(cmd)); err != nil {
		return "", err
	}
	buf := make([]byte, 8192)
	n, err := conn.Read(buf)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(buf[:n])), nil
}

func (w *WPAClient) Ping() error {
	reply, err := w.Command("PING")
	if err != nil {
		return err
	}
	if reply != "PONG" {
		return fmt.Errorf("unexpected wpa_supplicant ping reply: %q", reply)
	}
	return nil
}

func (w *WPAClient) Status() (map[string]string, error) {
	reply, err := w.Command("STATUS")
	if err != nil {
		return nil, err
	}
	out := make(map[string]string)
	for _, line := range strings.Split(reply, "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			out[k] = v
		}
	}
	return out, nil
}

func (w *WPAClient) ScanResults() ([]WiFiNetwork, error) {
	_, _ = w.Command("SCAN")
	reply, err := w.Command("SCAN_RESULTS")
	if err != nil {
		return nil, err
	}
	return parseWPAScanResults(reply), nil
}

func parseWPAScanResults(raw string) []WiFiNetwork {
	lines := strings.Split(raw, "\n")
	var nets []WiFiNetwork
	for i, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || (i == 0 && strings.HasPrefix(line, "bssid")) {
			continue
		}
		parts := strings.SplitN(line, "\t", 5)
		if len(parts) < 5 {
			continue
		}
		freq, _ := strconv.Atoi(parts[1])
		sig, _ := strconv.Atoi(parts[2])
		ssid := strings.TrimSpace(parts[4])
		if ssid == "" {
			continue
		}
		nets = append(nets, WiFiNetwork{
			BSSID:    parts[0],
			FreqMHz:  freq,
			SignalDB: sig,
			Flags:    parts[3],
			SSID:     ssid,
		})
	}
	sort.Slice(nets, func(i, j int) bool { return nets[i].SignalDB > nets[j].SignalDB })
	return nets
}

func sanitizeWPAString(s string) (string, error) {
	if s == "" || strings.ContainsAny(s, "\r\n\"") {
		return "", errors.New("invalid Wi-Fi parameter characters")
	}
	return s, nil
}

func (w *WPAClient) Connect(ssid, psk string) error {
	if _, err := sanitizeWPAString(ssid); err != nil {
		return fmt.Errorf("ssid: %w", err)
	}
	if psk != "" {
		if _, err := sanitizeWPAString(psk); err != nil {
			return fmt.Errorf("psk: %w", err)
		}
	}
	idStr, err := w.Command("ADD_NETWORK")
	if err != nil {
		return err
	}
	netID, err := strconv.Atoi(strings.TrimSpace(idStr))
	if err != nil {
		return fmt.Errorf("ADD_NETWORK failed: %q", idStr)
	}
	checkOK := func(cmd string) error {
		rep, err := w.Command(cmd)
		if err != nil {
			return err
		}
		if rep != "OK" {
			return fmt.Errorf("wpa command failed: %q", rep)
		}
		return nil
	}
	if err := checkOK(fmt.Sprintf(`SET_NETWORK %d ssid "%s"`, netID, ssid)); err != nil {
		return err
	}
	if psk == "" {
		if err := checkOK(fmt.Sprintf("SET_NETWORK %d key_mgmt NONE", netID)); err != nil {
			return err
		}
	} else {
		if err := checkOK(fmt.Sprintf(`SET_NETWORK %d psk "%s"`, netID, psk)); err != nil {
			return err
		}
	}
	if err := checkOK(fmt.Sprintf("SELECT_NETWORK %d", netID)); err != nil {
		return err
	}
	_, _ = w.Command("SAVE_CONFIG")
	return nil
}

func (w *WPAClient) Disconnect() error {
	rep, err := w.Command("DISCONNECT")
	if err != nil {
		return err
	}
	if rep != "OK" {
		return fmt.Errorf("disconnect failed: %q", rep)
	}
	return nil
}

// NetworkManager tracks link state, saved Wi-Fi credentials, and wpa_supplicant control.
type NetworkManager struct {
	mu           sync.Mutex
	rt           *osRuntime
	sysNetDir    string
	resolvPath   string
	wpaCtrlDirs  []string
	profiles     map[string]SavedWiFiProfile
	lastOnline   bool
	initialized  bool
	pollInterval time.Duration
}

func newNetworkManager(rt *osRuntime, sysNetDir, resolvPath string) *NetworkManager {
	if sysNetDir == "" {
		sysNetDir = defaultSysNetDir
	}
	if resolvPath == "" {
		resolvPath = defaultResolvConf
	}
	nm := &NetworkManager{
		rt:           rt,
		sysNetDir:    sysNetDir,
		resolvPath:   resolvPath,
		wpaCtrlDirs:  []string{defaultWPACtrlDir, fallbackWPACtrlDir},
		profiles:     make(map[string]SavedWiFiProfile),
		pollInterval: 10 * time.Second,
	}
	nm.loadProfiles()
	return nm
}

func (n *NetworkManager) loadProfiles() {
	if n.rt == nil || n.rt.store == nil {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, dir := range n.rt.store.SearchDirs() {
		if dir == "" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, wifiProfilesFileName))
		if err != nil {
			continue
		}
		plain, upgrade, err := openSecret(dir, wifiProfilesFileName, raw)
		if err != nil {
			n.rt.store.logSecretError(wifiProfilesFileName, err)
			continue
		}
		var list []SavedWiFiProfile
		if json.Unmarshal(plain, &list) == nil {
			for _, p := range list {
				if p.SSID != "" {
					n.profiles[p.SSID] = p
				}
			}
			if upgrade {
				// Plain JSON from before the secrets were sealed, or the weaker
				// salt-only key: seal it again now.
				if err := n.saveProfilesLocked(); err != nil {
					n.rt.store.logSecretError(wifiProfilesFileName, err)
				}
			}
			return
		}
	}
}

func (n *NetworkManager) saveProfilesLocked() error {
	if n.rt == nil || n.rt.store == nil {
		return nil
	}
	dir, err := n.rt.store.StateDir()
	if err != nil {
		return err
	}
	list := make([]SavedWiFiProfile, 0, len(n.profiles))
	for _, p := range n.profiles {
		list = append(list, p)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].SSID < list[j].SSID })
	raw, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return writeSecretFile(dir, wifiProfilesFileName, append(raw, '\n'))
}

func (n *NetworkManager) SaveProfile(ssid, psk string) error {
	if _, err := sanitizeWPAString(ssid); err != nil {
		return err
	}
	if psk != "" {
		if _, err := sanitizeWPAString(psk); err != nil {
			return err
		}
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	n.profiles[ssid] = SavedWiFiProfile{SSID: ssid, PSK: psk}
	return n.saveProfilesLocked()
}

func (n *NetworkManager) ForgetProfile(ssid string) (bool, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if _, ok := n.profiles[ssid]; !ok {
		return false, nil
	}
	delete(n.profiles, ssid)
	return true, n.saveProfilesLocked()
}

func (n *NetworkManager) Snapshot() NetworkSnapshot {
	snap := inspectNetwork(n.sysNetDir, n.resolvPath)
	n.mu.Lock()
	for ssid := range n.profiles {
		snap.SavedSSIDs = append(snap.SavedSSIDs, ssid)
	}
	n.mu.Unlock()
	sort.Strings(snap.SavedSSIDs)
	return snap
}

func (n *NetworkManager) findWPAClient() (*WPAClient, error) {
	snap := n.Snapshot()
	ifaces := []string{}
	if snap.WifiIface != "" {
		ifaces = append(ifaces, snap.WifiIface)
	}
	ifaces = append(ifaces, "wlan0")
	for _, dir := range n.wpaCtrlDirs {
		for _, iface := range ifaces {
			sock := filepath.Join(dir, iface)
			if _, err := os.Stat(sock); err == nil {
				return newWPAClient(sock), nil
			}
		}
	}
	return nil, errors.New("wpa_supplicant control socket not found")
}

func (n *NetworkManager) CheckConnectivity() bool {
	snap := n.Snapshot()
	n.mu.Lock()
	changed := !n.initialized || n.lastOnline != snap.Online
	n.lastOnline = snap.Online
	n.initialized = true
	n.mu.Unlock()

	if changed && n.rt != nil && n.rt.bus != nil {
		evType := "offline"
		if snap.Online {
			evType = "online"
		}
		n.rt.bus.Publish(OSEvent{
			Topic:  "network",
			Type:   evType,
			Source: "net-mgr",
			Payload: map[string]any{
				"online":     snap.Online,
				"wifi_iface": snap.WifiIface,
			},
		})
	}
	return snap.Online
}

func (n *NetworkManager) Run(ctx context.Context) error {
	if n.rt != nil && n.rt.logs != nil {
		n.rt.logs.Log("info", "net-mgr", "network monitor started")
	}
	n.CheckConnectivity()
	ticker := time.NewTicker(n.pollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			n.CheckConnectivity()
		}
	}
}

func runNetCommand(out io.Writer, args []string, rt *osRuntime) error {
	if rt == nil || rt.net == nil {
		return errors.New("network manager unavailable")
	}
	if len(args) == 0 || (len(args) == 1 && args[0] == "status") {
		snap := rt.net.Snapshot()
		fmt.Fprintf(out, "Network: online=%v wifi=%s dns=%v saved_ssids=%d\n",
			snap.Online, nonEmpty(snap.WifiIface, "-"), snap.Nameservers, len(snap.SavedSSIDs))
		for _, iface := range snap.Interfaces {
			fmt.Fprintf(out, "  %-10s up=%-5v wifi=%-5v state=%-8s addrs=%v\n",
				iface.Name, iface.Up, iface.Wireless, nonEmpty(iface.OperState, "-"), iface.Addrs)
		}
		return nil
	}
	if args[0] != "wifi" || len(args) < 2 {
		return errors.New("usage: net status | net wifi save|forget|scan|connect|disconnect ...")
	}
	switch args[1] {
	case "save":
		if len(args) < 3 || len(args) > 4 {
			return errors.New("usage: net wifi save <ssid> [psk]")
		}
		psk := ""
		if len(args) == 4 {
			psk = args[3]
		}
		if err := rt.net.SaveProfile(args[2], psk); err != nil {
			return err
		}
		fmt.Fprintf(out, "Saved Wi-Fi profile %q\n", args[2])
		return nil
	case "forget":
		if len(args) != 3 {
			return errors.New("usage: net wifi forget <ssid>")
		}
		removed, err := rt.net.ForgetProfile(args[2])
		if err != nil {
			return err
		}
		if !removed {
			return fmt.Errorf("unknown Wi-Fi profile %q", args[2])
		}
		fmt.Fprintf(out, "Forgot Wi-Fi profile %q\n", args[2])
		return nil
	case "scan":
		if rt.privacy != nil {
			if err := rt.privacy.CheckDirectNetwork("wifi.scan", "wpa_supplicant"); err != nil {
				return err
			}
		}
		client, err := rt.net.findWPAClient()
		if err != nil {
			return err
		}
		nets, err := client.ScanResults()
		if err != nil {
			return err
		}
		if len(nets) == 0 {
			fmt.Fprintln(out, "No Wi-Fi networks found.")
			return nil
		}
		for _, ap := range nets {
			fmt.Fprintf(out, "%-24s %4ddBm %4dMHz %s\n", ap.SSID, ap.SignalDB, ap.FreqMHz, ap.Flags)
		}
		return nil
	case "connect":
		if len(args) < 3 || len(args) > 4 {
			return errors.New("usage: net wifi connect <ssid> [psk]")
		}
		if rt.privacy != nil {
			if err := rt.privacy.CheckDirectNetwork("wifi.connect", args[2]); err != nil {
				return err
			}
		}
		psk := ""
		if len(args) == 4 {
			psk = args[3]
		}
		client, err := rt.net.findWPAClient()
		if err != nil {
			return err
		}
		if err := client.Connect(args[2], psk); err != nil {
			return err
		}
		_ = rt.net.SaveProfile(args[2], psk)
		fmt.Fprintf(out, "Connecting to Wi-Fi %q\n", args[2])
		return nil
	case "disconnect":
		client, err := rt.net.findWPAClient()
		if err != nil {
			return err
		}
		if err := client.Disconnect(); err != nil {
			return err
		}
		fmt.Fprintln(out, "Disconnected Wi-Fi.")
		return nil
	default:
		return errors.New("usage: net wifi save|forget|scan|connect|disconnect ...")
	}
}
