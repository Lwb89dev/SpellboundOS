package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/prop"
)

const (
	bluezName              = "org.bluez"
	adapterInterface       = "org.bluez.Adapter1"
	deviceInterface        = "org.bluez.Device1"
	managerInterface       = "org.freedesktop.DBus.ObjectManager"
	propertiesInterface    = "org.freedesktop.DBus.Properties"
	gattManager            = "org.bluez.GattManager1"
	advertisingManager     = "org.bluez.LEAdvertisingManager1"
	gattService            = "org.bluez.GattService1"
	gattCharacteristic     = "org.bluez.GattCharacteristic1"
	advertisementInterface = "org.bluez.LEAdvertisement1"
	serviceUUID            = "8d53a401-52c0-4b71-9e2f-aee7cfde4800"
	writeUUID              = "8d53a402-52c0-4b71-9e2f-aee7cfde4800"
	notifyUUID             = "8d53a403-52c0-4b71-9e2f-aee7cfde4800"
	appPath                = dbus.ObjectPath("/dev/spellboundfit/watch")
	servicePath            = appPath + "/service"
	writePath              = servicePath + "/write"
	notifyPath             = servicePath + "/notify"
	advertisementPath      = dbus.ObjectPath("/dev/spellboundfit/advertisement")
)

type gattObjects map[dbus.ObjectPath]map[string]map[string]dbus.Variant

type watchGATT struct {
	mu        sync.Mutex
	conn      *dbus.Conn
	owner     dbus.Sender
	adapter   dbus.ObjectPath
	psk       []byte
	device    watchDevice
	peer      dbus.ObjectPath
	link      watchLink
	pending   []byte
	notifying bool
	deadline  time.Time
}

func (peripheral *watchGATT) reset() {
	peripheral.link = watchLink{}
	peripheral.pending = nil
	peripheral.peer = ""
	peripheral.deadline = time.Time{}
}

func (peripheral *watchGATT) notify(sender dbus.Sender, enabled bool) *dbus.Error {
	if sender != peripheral.owner {
		return dbus.NewError("org.bluez.Error.NotAuthorized", nil)
	}
	peripheral.mu.Lock()
	defer peripheral.mu.Unlock()
	if !enabled {
		peripheral.reset()
	}
	peripheral.notifying = enabled
	return nil
}

func (peripheral *watchGATT) write(sender dbus.Sender, value []byte, options map[string]dbus.Variant) *dbus.Error {
	if sender != peripheral.owner {
		return dbus.NewError("org.bluez.Error.NotAuthorized", nil)
	}
	device, ok := options["device"].Value().(dbus.ObjectPath)
	if !ok || !strings.HasPrefix(string(device), string(peripheral.adapter)+"/dev_") || len(value) < 1 || len(value) > 512 {
		return dbus.NewError("org.bluez.Error.InvalidArguments", nil)
	}
	if offset, ok := options["offset"].Value().(uint16); ok && offset != 0 {
		return dbus.NewError("org.bluez.Error.InvalidOffset", nil)
	}

	peripheral.mu.Lock()
	defer peripheral.mu.Unlock()
	if !peripheral.notifying {
		return dbus.NewError("org.bluez.Error.NotPermitted", nil)
	}
	now := time.Now()
	if peripheral.peer != "" && !peripheral.link.authenticated && now.After(peripheral.deadline) {
		peripheral.reset()
	}
	if peripheral.peer != "" && peripheral.peer != device {
		return dbus.NewError("org.bluez.Error.NotPermitted", nil)
	}
	if peripheral.peer == "" {
		peripheral.peer = device
		peripheral.deadline = now.Add(12 * time.Second)
	}
	peripheral.pending = append(peripheral.pending, value...)
	if err := peripheral.process(); err != nil {
		peripheral.reset()
		return dbus.NewError("org.bluez.Error.Failed", []any{"secure record rejected"})
	}
	return nil
}

func (peripheral *watchGATT) process() error {
	for len(peripheral.pending) >= 2 {
		length := int(binary.LittleEndian.Uint16(peripheral.pending[:2]))
		if length < 1 || length > maxPacket {
			return errors.New("invalid BLE record length")
		}
		if len(peripheral.pending) < length+2 {
			break
		}
		packet := peripheral.pending[2 : length+2]
		peripheral.pending = peripheral.pending[length+2:]
		reply, err := peripheral.link.reply(peripheral.psk, packet, peripheral.device)
		if err != nil {
			return err
		}
		if len(reply) == 0 {
			continue
		}
		wire := binary.LittleEndian.AppendUint16(nil, uint16(len(reply)))
		wire = append(wire, reply...)
		for offset := 0; offset < len(wire); offset += 20 {
			changed := map[string]dbus.Variant{"Value": dbus.MakeVariant(wire[offset:min(offset+20, len(wire))])}
			if err := peripheral.conn.Emit(notifyPath, propertiesInterface+".PropertiesChanged", gattCharacteristic,
				changed, []string{}); err != nil {
				return err
			}
		}
	}
	return nil
}

func (peripheral *watchGATT) deviceChanged(event *dbus.Signal) {
	if event == nil || event.Sender != string(peripheral.owner) || len(event.Body) < 2 || event.Body[0] != deviceInterface {
		return
	}
	properties, ok := event.Body[1].(map[string]dbus.Variant)
	if !ok {
		return
	}
	connected, ok := properties["Connected"].Value().(bool)
	if !ok || connected {
		return
	}
	peripheral.mu.Lock()
	defer peripheral.mu.Unlock()
	if event.Path == peripheral.peer {
		peripheral.reset()
	}
}

func variantProps(in map[string]any) map[string]dbus.Variant {
	out := make(map[string]dbus.Variant, len(in))
	for key, value := range in {
		out[key] = dbus.MakeVariant(value)
	}
	return out
}

func exportProperties(conn *dbus.Conn, path dbus.ObjectPath, interfaces map[string]map[string]dbus.Variant) error {
	props := make(map[string]map[string]*prop.Prop, len(interfaces))
	for iface, fields := range interfaces {
		props[iface] = make(map[string]*prop.Prop, len(fields))
		for name, value := range fields {
			props[iface][name] = &prop.Prop{Value: value.Value()}
		}
	}
	_, err := prop.Export(conn, path, props)
	return err
}

func (peripheral *watchGATT) export(released chan<- struct{}) error {
	objects := gattObjects{
		servicePath: {gattService: variantProps(map[string]any{"UUID": serviceUUID, "Primary": true})},
		writePath:   {gattCharacteristic: variantProps(map[string]any{"UUID": writeUUID, "Service": servicePath, "Flags": []string{"write"}})},
		notifyPath:  {gattCharacteristic: variantProps(map[string]any{"UUID": notifyUUID, "Service": servicePath, "Flags": []string{"notify"}})},
	}
	for path, props := range objects {
		if err := exportProperties(peripheral.conn, path, props); err != nil {
			return err
		}
	}
	advertisement := map[string]map[string]dbus.Variant{advertisementInterface: variantProps(map[string]any{
		"Type": "peripheral", "ServiceUUIDs": []string{serviceUUID}, "LocalName": "SB Watch",
	})}
	if err := exportProperties(peripheral.conn, advertisementPath, advertisement); err != nil {
		return err
	}
	exported := []struct {
		path    dbus.ObjectPath
		iface   string
		methods map[string]any
	}{
		{appPath, managerInterface, map[string]any{"GetManagedObjects": func() (gattObjects, *dbus.Error) { return objects, nil }}},
		{writePath, gattCharacteristic, map[string]any{"WriteValue": peripheral.write}},
		{notifyPath, gattCharacteristic, map[string]any{
			"StartNotify": func(sender dbus.Sender) *dbus.Error { return peripheral.notify(sender, true) },
			"StopNotify":  func(sender dbus.Sender) *dbus.Error { return peripheral.notify(sender, false) },
		}},
		{advertisementPath, advertisementInterface, map[string]any{"Release": func(sender dbus.Sender) *dbus.Error {
			if sender != peripheral.owner {
				return dbus.NewError("org.bluez.Error.NotAuthorized", nil)
			}
			select {
			case released <- struct{}{}:
			default:
			}
			return nil
		}}},
	}
	for _, export := range exported {
		if err := peripheral.conn.ExportMethodTable(export.methods, export.path, export.iface); err != nil {
			return err
		}
	}
	return nil
}

func findAdapter(objects gattObjects) (dbus.ObjectPath, error) {
	var adapters []dbus.ObjectPath
	for path, ifaces := range objects {
		powered, _ := ifaces[adapterInterface]["Powered"].Value().(bool)
		if powered && ifaces[gattManager] != nil && ifaces[advertisingManager] != nil {
			adapters = append(adapters, path)
		}
	}
	if len(adapters) == 0 {
		return "", errors.New("BlueZ has no powered adapter with GATT and LE advertising support")
	}
	slices.Sort(adapters)
	return adapters[0], nil
}

func serveBlueZ(ctx context.Context, out io.Writer, psk []byte, device watchDevice) error {
	conn, err := dbus.ConnectSystemBus()
	if err != nil {
		return err
	}
	defer conn.Close()
	connect, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var owner string
	if err := conn.BusObject().CallWithContext(connect, "org.freedesktop.DBus.GetNameOwner", 0, bluezName).Store(&owner); err != nil {
		return err
	}
	var objects gattObjects
	if err := conn.Object(owner, "/").CallWithContext(connect, managerInterface+".GetManagedObjects", 0).Store(&objects); err != nil {
		return err
	}
	adapter, err := findAdapter(objects)
	if err != nil {
		return err
	}
	peripheral := watchGATT{conn: conn, owner: dbus.Sender(owner), adapter: adapter, psk: psk, device: device}
	released := make(chan struct{}, 1)
	if err := peripheral.export(released); err != nil {
		return err
	}
	incoming := make(chan *dbus.Signal, 16)
	conn.Signal(incoming)
	defer conn.RemoveSignal(incoming)
	if err := conn.AddMatchSignalContext(connect, dbus.WithMatchSender(owner), dbus.WithMatchInterface(propertiesInterface),
		dbus.WithMatchMember("PropertiesChanged"), dbus.WithMatchPathNamespace(adapter)); err != nil {
		return err
	}
	if err := conn.AddMatchSignalContext(connect, dbus.WithMatchSender("org.freedesktop.DBus"),
		dbus.WithMatchInterface("org.freedesktop.DBus"), dbus.WithMatchMember("NameOwnerChanged"),
		dbus.WithMatchArg(0, bluezName)); err != nil {
		return err
	}
	target := conn.Object(owner, adapter)
	options := map[string]dbus.Variant{}
	if err := target.CallWithContext(connect, gattManager+".RegisterApplication", 0, appPath, options).Err; err != nil {
		return err
	}
	if err := target.CallWithContext(connect, advertisingManager+".RegisterAdvertisement", 0, advertisementPath, options).Err; err != nil {
		return err
	}
	fmt.Fprintln(out, "SpellboundFit is advertising over Bluetooth LE.")
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-conn.Context().Done():
			return errors.New("system D-Bus disconnected")
		case <-released:
			return errors.New("BlueZ released the advertisement")
		case event := <-incoming:
			if event != nil && event.Name == "org.freedesktop.DBus.NameOwnerChanged" &&
				len(event.Body) == 3 && event.Body[0] == bluezName && event.Body[1] == owner {
				return errors.New("BlueZ stopped")
			}
			peripheral.deviceChanged(event)
		}
	}
}
