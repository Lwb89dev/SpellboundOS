package main

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/crypto/scrypt"
	"golang.org/x/term"
)

const vaultMagic = "SBFK\x01"
const vaultSalt = 16
const vaultNonce = 12
const vaultKey = 32
const vaultSize = len(vaultMagic) + vaultSalt + vaultNonce + vaultKey + 16

func vaultCipher(passphrase, salt []byte) (cipher.AEAD, error) {
	key, err := scrypt.Key(passphrase, salt, 1<<17, 8, 1, 32)
	if err != nil {
		return nil, err
	}
	defer clear(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func sealPairing(passphrase, psk []byte) ([]byte, error) {
	if len(psk) != vaultKey || len(passphrase) == 0 {
		return nil, errors.New("invalid pairing material")
	}
	header := make([]byte, len(vaultMagic)+vaultSalt+vaultNonce)
	copy(header, vaultMagic)
	if _, err := rand.Read(header[len(vaultMagic):]); err != nil {
		return nil, err
	}
	aead, err := vaultCipher(passphrase, header[len(vaultMagic):len(vaultMagic)+vaultSalt])
	if err != nil {
		return nil, err
	}
	return aead.Seal(header, header[len(header)-vaultNonce:], psk, header), nil
}

func openPairing(passphrase, envelope []byte) ([]byte, error) {
	if len(envelope) != vaultSize || string(envelope[:len(vaultMagic)]) != vaultMagic {
		return nil, errors.New("invalid pairing archive")
	}
	nonceOffset := len(vaultMagic) + vaultSalt
	encryptedOffset := nonceOffset + vaultNonce
	aead, err := vaultCipher(passphrase, envelope[len(vaultMagic):nonceOffset])
	if err != nil {
		return nil, err
	}
	plain, err := aead.Open(nil, envelope[nonceOffset:encryptedOffset], envelope[encryptedOffset:], envelope[:encryptedOffset])
	if err != nil {
		return nil, errors.New("pairing archive authentication failed")
	}
	return plain, nil
}

func savePairing(path string, envelope []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(dir, ".pairing-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	defer temp.Close()
	if _, err := temp.Write(envelope); err != nil {
		return err
	}
	if err := temp.Sync(); err != nil {
		return err
	}
	return os.Link(temp.Name(), path)
}

func readPairing(path string, passphrase []byte) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() != int64(vaultSize) {
		return nil, errors.New("expected a private, regular pairing archive")
	}
	envelope, err := io.ReadAll(io.LimitReader(file, int64(vaultSize)+1))
	if err != nil {
		return nil, err
	}
	return openPairing(passphrase, envelope)
}

func promptSecret(label string) ([]byte, error) {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return nil, errors.New("an interactive terminal is required to unlock the pairing archive")
	}
	fmt.Fprint(os.Stderr, label)
	value, err := term.ReadPassword(fd)
	fmt.Fprintln(os.Stderr)
	return value, err
}

func runCompanion(out io.Writer, args []string) error {
	return runCompanionWithRuntime(out, args, nil)
}

func runCompanionWithRuntime(out io.Writer, args []string, rt *osRuntime) error {
	if len(args) == 0 || (len(args) == 1 && args[0] == "status") {
		hci := listDirNames("/sys/class/bluetooth")
		_, dbusErr := os.Stat("/run/dbus/system_bus_socket")
		fmt.Fprintf(out, "Companion BLE: protocol=v1+v2(X25519) service=%s\n", serviceUUID)
		fmt.Fprintf(out, "  BlueZ D-Bus socket: %v  HCI adapters: %v  UART: %v\n",
			dbusErr == nil, hci, listMatchingNames("/dev", "ttyHS"))
		if rt != nil {
			if srv := rt.ble.Load(); srv != nil {
				fmt.Fprintf(out, "  link: authenticated=%v", srv.Authenticated())
			} else {
				fmt.Fprint(out, "  link: GATT server not started")
			}
			if seen := rt.linkSeenNS.Load(); seen != 0 {
				fmt.Fprintf(out, " last_frame=%s ago", (monoNow() - time.Duration(seen-1)).Truncate(time.Second))
			}
			fmt.Fprintln(out)
		}
		return nil
	}
	if len(args) == 2 && args[0] == "pairing-key" && args[1] == "--rotate" {
		if _, err := rotateBLEPSK(defaultStateDir); err != nil {
			return err
		}
		if rt != nil && rt.logs != nil {
			rt.logs.Log("notice", "ble", "pairing key rotated (persistent=%v); reboot to advertise with it", userdataMounted)
		}
		fmt.Fprintln(out, "pairing key rotated; reboot, then read it with: companion pairing-key")
		return nil
	}
	if len(args) >= 1 && args[0] == "pair" {
		return runPairCommand(rt, args[1:], out)
	}
	if len(args) == 1 && args[0] == "ble-autostart" {
		skip, err := watchBT.skipBoot()
		if err != nil && rt != nil && rt.logs != nil {
			rt.logs.Log("warn", "ble", "boot without Bluetooth: %v", err)
		}
		if skip {
			if rt != nil && rt.logs != nil {
				rt.logs.Log("notice", "ble", "this boot runs without Bluetooth, as asked; the next one has it")
			}
			return nil
		}
	}
	if len(args) == 1 && (args[0] == "ble-autostart" || args[0] == "pairing-key") {
		// The pairing key lives in the state directory (userdata when it is
		// mounted), so the phone reconnects after every reboot.
		key, created, err := loadOrCreateBLEPSK(defaultStateDir)
		if err != nil {
			return err
		}
		if args[0] == "pairing-key" {
			fmt.Fprintf(out, "PAIRINGKEY %s persistent=%v\n", hex.EncodeToString(key), userdataMounted)
			return nil
		}
		if rt != nil && rt.logs != nil {
			rt.logs.Log("notice", "ble", "pairing key loaded (new=%v persistent=%v)", created, userdataMounted)
		}
		args = []string{"ble-start", "--psk", hex.EncodeToString(key)}
	}
	if len(args) >= 1 && args[0] == "ble-address" {
		return runBLEAddressCommand(out, args[1:], rt)
	}
	if args[0] == "ble-start" {
		var psk []byte
		var addr bleAddress
		haveAddr := false
		rest := args[1:]
		for len(rest) > 0 {
			if len(rest) < 2 {
				return errors.New("usage: companion ble-start [--psk <64hex>] [--addr <aa:bb:cc:dd:ee:ff>]")
			}
			switch rest[0] {
			case "--psk":
				var err error
				psk, err = hex.DecodeString(rest[1])
				if err != nil || len(psk) != vaultKey {
					return errors.New("psk must be 64 hex characters (32 bytes)")
				}
			case "--addr":
				var err error
				if addr, err = parseBLEAddress(rest[1]); err != nil {
					return fmt.Errorf("addr: %w", err)
				}
				haveAddr = true
			default:
				return errors.New("usage: companion ble-start [--psk <64hex>] [--addr <aa:bb:cc:dd:ee:ff>]")
			}
			rest = rest[2:]
		}
		if psk == nil {
			psk = make([]byte, vaultKey)
			if _, err := rand.Read(psk); err != nil {
				return err
			}
		}
		if !haveAddr {
			// This watch's own address, drawn once and kept with the pairing key.
			var created bool
			var err error
			if addr, created, err = loadOrCreateBLEAddress(defaultStateDir); err != nil {
				return err
			}
			if created && rt != nil && rt.logs != nil {
				rt.logs.Log("notice", "ble", "new Bluetooth address drawn (persistent=%v): the phone must be paired again", userdataMounted)
			}
		}
		uartFile, err := openBroadcomUART(defaultBTUARTPort, defaultBCMFirmware, addr, func(msg string) {
			fmt.Fprintln(out, "  "+msg)
		})
		if err != nil {
			return err
		}
		var device watchDevice
		var logs *RingLog
		rootCtx := context.Background()
		if rt != nil {
			device = newOSWatchBridge(rt, true)
			logs = rt.logs
			if rt.rootCtx != nil {
				rootCtx = rt.rootCtx
			}
		} else {
			device = linuxWatch{powerSupply: defaultPowerSupplyDir, allowClockSet: true}
		}
		if err := verifyFIPSSelfTest(); err != nil {
			return fmt.Errorf("FIPS 140-3 power-on self-test failed: %w", err)
		}
		srv := newHCIGATTServer(uartFile, psk, device, "SB Watch", logs)
		srv.fipsOnly = true
		srv.link = watchLink{fipsOnly: true}
		if rt != nil && rt.pairing != nil {
			srv.attachPairing(rt.pairing, func(key []byte) error { return storeBLEPSK(defaultStateDir, key) })
			rt.pairing.changed = rt.pairingChanged
		}
		if rt != nil && rt.media != nil {
			rt.media.mu.Lock()
			rt.media.onRemoteCmd = srv.sendMediaCommand
			rt.media.mu.Unlock()
		}
		if rt != nil {
			rt.ble.Store(srv)
		}
		if rt != nil {
			// Calls on the watch ride on the same controller, once it is set up.
			go func() {
				time.Sleep(3 * time.Second)
				rt.applyPhoneCalls()
			}()
		}
		go func() {
			defer uartFile.Close()
			if err := srv.Run(rootCtx); err != nil && logs != nil {
				logs.Log("warn", "ble-hci", "BLE GATT server exited: %v", err)
			}
		}()
		fmt.Fprintf(out, "BLE GATT peripheral started (name=\"SB Watch\", addr=%s, proto=v3-FIPS-140-3, go_fips140: %s)\n", addr, fipsModuleSummary())
		fmt.Fprintf(out, "Pairing key (paste into SpellboundFit): %s\n", hex.EncodeToString(psk))
		return nil
	}
	if len(args) < 2 || len(args) > 3 ||
		(args[0] != "provision" && args[0] != "serve") ||
		(len(args) == 3 && (args[0] != "serve" || args[2] != "--allow-clock-set")) {
		return errors.New("usage: companion status | pair [status|cancel] | ble-start [--psk <64hex>] [--addr <mac>] | ble-autostart | ble-address [--rotate] | pairing-key [--rotate] | provision <archive> | serve <archive> [--allow-clock-set]")
	}
	passphrase, err := promptSecret("Watch archive passphrase: ")
	if err != nil {
		return err
	}
	defer clear(passphrase)
	if args[0] == "provision" {
		if len(passphrase) == 0 {
			return errors.New("the archive requires a passphrase")
		}
		confirmation, err := promptSecret("Repeat passphrase: ")
		if err != nil {
			return err
		}
		defer clear(confirmation)
		if !bytes.Equal(passphrase, confirmation) {
			return errors.New("passphrases differ")
		}
		var psk [vaultKey]byte
		if _, err := rand.Read(psk[:]); err != nil {
			return err
		}
		defer clear(psk[:])
		archive, err := sealPairing(passphrase, psk[:])
		if err != nil {
			return err
		}
		if err := savePairing(args[1], archive); err != nil {
			return err
		}
		fmt.Fprintf(out, "Pairing key (copy privately into SpellboundFit): %s\n", hex.EncodeToString(psk[:]))
		return nil
	}
	psk, err := readPairing(args[1], passphrase)
	if err != nil {
		return err
	}
	clear(passphrase)
	defer clear(psk)
	var device watchDevice
	if rt != nil {
		device = newOSWatchBridge(rt, len(args) == 3)
	} else {
		device = linuxWatch{powerSupply: "/sys/class/power_supply", allowClockSet: len(args) == 3}
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	return serveBlueZ(ctx, out, psk, device)
}

// runBLEAddressCommand implements `companion ble-address [--rotate]`.
func runBLEAddressCommand(out io.Writer, args []string, rt *osRuntime) error {
	if len(args) == 1 && args[0] == "--rotate" {
		addr, err := rotateBLEAddress(defaultStateDir)
		if err != nil {
			return err
		}
		if rt != nil && rt.logs != nil {
			rt.logs.Log("notice", "ble", "Bluetooth address rotated (persistent=%v); reboot, then pair the phone again", userdataMounted)
		}
		fmt.Fprintf(out, "new Bluetooth address %s; reboot, then pair the phone again\n", addr)
		return nil
	}
	if len(args) != 0 {
		return errors.New("usage: companion ble-address [--rotate]")
	}
	addr, created, err := loadOrCreateBLEAddress(defaultStateDir)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "BLEADDRESS %s persistent=%v new=%v\n", addr, userdataMounted, created)
	return nil
}

// runPairCommand is the console side of "Pair phone": companion pair [status|cancel|accept|reject].
// The console is the owner's own USB shell, so it may stand in for the touch
// screen (accept/reject); the number is still compared by the owner.
func runPairCommand(rt *osRuntime, args []string, out io.Writer) error {
	if rt == nil || rt.pairing == nil {
		return errors.New("pairing needs the running watch OS")
	}
	hub := rt.pairing
	action := "open"
	if len(args) > 0 {
		action = args[0]
	}
	switch action {
	case "open":
		hub.Open(0)
	case "cancel":
		hub.Cancel()
	case "accept":
		hub.Accept()
	case "reject":
		hub.Reject()
	case "status":
	default:
		return errors.New("usage: companion pair [open|status|cancel|accept|reject]")
	}
	st := hub.Status()
	names := map[pairPhase]string{pairIdle: "idle", pairWaiting: "waiting", pairComparing: "comparing",
		pairAccepted: "accepted", pairSucceeded: "paired", pairFailed: "failed"}
	fmt.Fprintf(out, "pairing: %s", names[st.Phase])
	if st.Code != "" {
		fmt.Fprintf(out, " · number %s", pairCodeText(st.Code))
	}
	if st.Remaining > 0 {
		fmt.Fprintf(out, " · %s left", st.Remaining.Round(time.Second))
	}
	if st.Reason != "" {
		fmt.Fprintf(out, " · %s", st.Reason)
	}
	fmt.Fprintln(out)
	return nil
}
