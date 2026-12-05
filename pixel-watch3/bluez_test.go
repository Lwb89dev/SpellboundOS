package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os/exec"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

func TestBlueZRegistrationAndNotify(t *testing.T) {
	daemon, err := exec.LookPath("dbus-daemon")
	if err != nil {
		t.Skip("dbus-daemon unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	bus := exec.CommandContext(ctx, daemon, "--session", "--nofork", "--print-address=1")
	stream, err := bus.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := bus.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cancel()
		bus.Wait()
	}()
	scanner := bufio.NewScanner(stream)
	if !scanner.Scan() {
		t.Fatal("D-Bus address unavailable")
	}
	t.Setenv("DBUS_SYSTEM_BUS_ADDRESS", scanner.Text())
	mock, err := dbus.ConnectSystemBus()
	if err != nil {
		t.Fatal(err)
	}
	defer mock.Close()
	if owner, err := mock.RequestName(bluezName, dbus.NameFlagDoNotQueue); err != nil || owner != dbus.RequestNameReplyPrimaryOwner {
		t.Fatalf("register mock BlueZ: %v", err)
	}

	adapter := dbus.ObjectPath("/org/bluez/hci0")
	objects := gattObjects{adapter: {
		adapterInterface:   variantProps(map[string]any{"Powered": true}),
		gattManager:        {},
		advertisingManager: {},
	}}
	registration := make(chan string, 1)
	export := func(path dbus.ObjectPath, iface string, methods map[string]any) {
		t.Helper()
		if err := mock.ExportMethodTable(methods, path, iface); err != nil {
			t.Fatal(err)
		}
	}
	export("/", managerInterface, map[string]any{
		"GetManagedObjects": func() (gattObjects, *dbus.Error) { return objects, nil },
	})
	export(adapter, gattManager, map[string]any{
		"RegisterApplication": func(sender dbus.Sender, path dbus.ObjectPath, options map[string]dbus.Variant) *dbus.Error {
			var registered gattObjects
			err := mock.Object(string(sender), path).CallWithContext(ctx, managerInterface+".GetManagedObjects", 0).Store(&registered)
			if err != nil {
				return dbus.MakeFailedError(err)
			}
			if registered[servicePath][gattService]["UUID"].Value() != serviceUUID ||
				registered[notifyPath][gattCharacteristic]["UUID"].Value() != notifyUUID {
				return dbus.MakeFailedError(errors.New("unexpected GATT application"))
			}
			return nil
		},
	})
	export(adapter, advertisingManager, map[string]any{
		"RegisterAdvertisement": func(sender dbus.Sender, path dbus.ObjectPath, options map[string]dbus.Variant) *dbus.Error {
			var advertised map[string]dbus.Variant
			err := mock.Object(string(sender), path).CallWithContext(ctx, propertiesInterface+".GetAll", 0,
				advertisementInterface).Store(&advertised)
			if err != nil {
				return dbus.MakeFailedError(err)
			}
			uuids, _ := advertised["ServiceUUIDs"].Value().([]string)
			if len(uuids) != 1 || uuids[0] != serviceUUID {
				return dbus.MakeFailedError(errors.New("unexpected advertisement"))
			}
			registration <- string(sender)
			return nil
		},
	})
	signals := make(chan *dbus.Signal, 8)
	mock.Signal(signals)
	defer mock.RemoveSignal(signals)
	if err := mock.AddMatchSignal(dbus.WithMatchInterface(propertiesInterface),
		dbus.WithMatchMember("PropertiesChanged"), dbus.WithMatchObjectPath(notifyPath)); err != nil {
		t.Fatal(err)
	}
	serverContext, stopServer := context.WithCancel(ctx)
	defer stopServer()
	server := make(chan error, 1)
	go func() {
		server <- serveBlueZ(serverContext, io.Discard, bytes.Repeat([]byte{1}, 32), &testWatch{})
	}()
	var owner string
	select {
	case owner = <-registration:
	case err := <-server:
		t.Fatalf("BlueZ server stopped during registration: %v", err)
	case <-ctx.Done():
		t.Fatal("BlueZ registration timed out")
	}
	if err := mock.Object(owner, notifyPath).CallWithContext(ctx, gattCharacteristic+".StartNotify", 0).Err; err != nil {
		t.Fatal(err)
	}
	wire := []byte{17, 0, wireHello}
	wire = append(wire, make([]byte, 16)...)
	options := map[string]dbus.Variant{"device": dbus.MakeVariant(adapter + "/dev_TEST")}
	for _, chunk := range [][]byte{wire[:1], wire[1:]} {
		if err := mock.Object(owner, writePath).CallWithContext(ctx, gattCharacteristic+".WriteValue", 0,
			chunk, options).Err; err != nil {
			t.Fatal(err)
		}
	}
	var reply []byte
	for len(reply) < 51 {
		select {
		case signal := <-signals:
			chunk := signal.Body[1].(map[string]dbus.Variant)["Value"].Value().([]byte)
			if len(chunk) > 20 {
				t.Fatal("notification exceeds the default ATT payload")
			}
			reply = append(reply, chunk...)
		case <-ctx.Done():
			t.Fatal("notification stream timed out")
		}
	}
	if len(reply) != 51 || binary.LittleEndian.Uint16(reply) != 49 || reply[2] != wireProof {
		t.Fatalf("unexpected pairing response length or kind")
	}
	stopServer()
	if err := <-server; err != nil {
		t.Fatal(err)
	}
}
