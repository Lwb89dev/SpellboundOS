//go:build linux

package main

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"fiatjaf.com/nostr"
	"fiatjaf.com/nostr/nip19"
)

//go:embed demo.json
var demoEvents []byte

func main() {
	if os.Getpid() == 1 {
		runInit()
		return
	}
	if err := run(os.Stdout, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func runInit() {
	for _, mount := range []struct{ path, filesystem string }{
		{"/proc", "proc"}, {"/sys", "sysfs"},
	} {
		if err := syscall.Mount(mount.filesystem, mount.path, mount.filesystem, 0, ""); err != nil {
			fmt.Fprintln(os.Stderr, mount.path, err)
		}
	}
	if cmdline, err := os.ReadFile("/proc/cmdline"); err == nil {
		if duration := trialDuration(string(cmdline)); duration > 0 {
			runBootTrial(duration)
		}
	}
	fmt.Println("SpellboundOS / Linux ARM64")
	_ = run(os.Stdout, nil)
	scanner := bufio.NewScanner(os.Stdin)
	for {
		fmt.Print("spellbound> ")
		if !scanner.Scan() {
			break
		}
		args := strings.Fields(scanner.Text())
		var err error
		if len(args) == 1 && args[0] == "poweroff" {
			err = syscall.Reboot(syscall.LINUX_REBOOT_CMD_POWER_OFF)
		} else if len(args) > 0 {
			err = run(os.Stdout, args)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
	}
	if err := scanner.Err(); err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	for {
		// Linux requires PID 1 to stay alive after console EOF.
		time.Sleep(time.Hour)
	}
}

func run(out io.Writer, args []string) error {
	if len(args) == 0 || (len(args) == 1 && args[0] == "help") {
		fmt.Fprintln(out, "demo | feed <relay> <npub-or-hex> | road <relay> <geohash> [geohash...]")
		fmt.Fprintln(out, "notifications <relay> <Label=npub> [Label=npub...]")
		fmt.Fprintln(out, "companion provision <archive> | companion serve <archive>")
		if os.Getpid() == 1 {
			fmt.Fprintln(out, "poweroff")
		}
		return nil
	}
	if args[0] == "companion" {
		return runCompanion(out, args[1:])
	}

	now := nostr.Timestamp(time.Now().Unix())
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	switch args[0] {
	case "demo":
		if len(args) != 1 {
			return errors.New("usage: demo")
		}
		return showDemo(out)
	case "feed":
		if len(args) != 3 {
			return errors.New("usage: feed <relay> <npub-or-hex>")
		}
		author, err := parseAuthor(args[2])
		if err != nil {
			return err
		}
		events, err := queryRelay(ctx, args[1], nostr.Filter{
			Authors: []nostr.PubKey{author}, Kinds: []nostr.Kind{1}, Until: now, Limit: 12,
		})
		if err != nil {
			return err
		}
		showNotes(out, events)
	case "notifications":
		if len(args) < 3 {
			return errors.New("usage: notifications <relay> <Label=npub> [Label=npub...]")
		}
		ids, err := parseIdentities(args[2:])
		if err != nil {
			return err
		}
		items, err := watchNotifications(ctx, args[1], ids, now)
		if err != nil {
			return err
		}
		showNotifications(out, items)
	case "road":
		if len(args) < 3 || len(args) > 11 {
			return errors.New("usage: road <relay> <one to nine geohashes>")
		}
		for _, cell := range args[2:] {
			if len(cell) < 4 || len(cell) > 6 || strings.ContainsFunc(cell, func(r rune) bool {
				return !strings.ContainsRune("0123456789bcdefghjkmnpqrstuvwxyz", r)
			}) {
				return errors.New("use geohashes of four to six lowercase characters")
			}
		}
		reports, votes, err := fetchRoadEvents(ctx, args[1], args[2:], now)
		if err != nil {
			return err
		}
		showRoad(out, reports, votes, now)
	default:
		return errors.New("unknown command, enter help")
	}
	return nil
}

func parseAuthor(input string) (nostr.PubKey, error) {
	if len(input) == 64 {
		return nostr.PubKeyFromHex(input)
	}
	if len(input) == 63 && strings.HasPrefix(strings.ToLower(input), "npub1") {
		_, value, err := nip19.Decode(input)
		if key, ok := value.(nostr.PubKey); err == nil && ok {
			return key, nil
		}
	}
	return nostr.PubKey{}, errors.New("expected a public npub or a hex public key")
}

func preview(content string) string {
	runes := []rune(content)
	if len(runes) > 160 {
		content = string(runes[:160]) + "…"
	}
	return strconv.QuoteToGraphic(content)
}

func showNotes(out io.Writer, notes []nostr.Event) {
	if len(notes) == 0 {
		fmt.Fprintln(out, "No verified notes.")
	}
	for _, note := range notes {
		fmt.Fprintf(out, "Note %s %s\n", note.ID.Hex(), preview(note.Content))
	}
}

func showDemo(out io.Writer) error {
	var events []nostr.Event
	if err := json.Unmarshal(demoEvents, &events); err != nil {
		return err
	}
	fmt.Fprintln(out, "Offline demo / signed synthetic events")
	var notes, reports, votes []nostr.Event
	for _, event := range events {
		if !event.CheckID() || !event.VerifySignature() {
			return errors.New("demo event failed verification")
		}
		switch event.Kind {
		case 1:
			notes = append(notes, event)
		case roadReport:
			reports = append(reports, event)
		case roadVote:
			votes = append(votes, event)
		}
	}
	showNotes(out, notes)
	showRoad(out, reports, votes, 1796400900)
	return nil
}
