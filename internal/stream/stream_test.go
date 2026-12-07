package stream

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestDecodeRoundTrip(t *testing.T) {
	since := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	for _, ev := range []any{
		&Hello{Type: TypeHello, Schema: Schema, Build: "v1", Catalog: "abc"},
		&Hosting{Type: TypeHosting, Share: "s", App: "custom", Target: "127.0.0.1", Ports: []Endpoint{{"tcp", 7777}},
			Primary: &Endpoint{"tcp", 7777}, HostID: "h", Invite: "potato://join/x", Lasting: true},
		&Guests{Type: TypeGuests, Guests: []Guest{{ID: "aaaa", Status: GuestPending, Since: since}}},
		&Port{Type: TypePort, Proto: "tcp", Port: 7777, Address: "127.0.0.1:7777", Problem: "refused"},
		&Joining{Type: TypeJoining, HostID: "h", Ports: []Endpoint{{"udp", 1}}, Bind: "127.0.0.1", ID: "f"},
		&Waiting{Type: TypeWaiting, ID: "f"},
		&Connection{Type: TypeConnection, State: StateDirect, Path: "198.51.100.7:1", LatencyMs: 3, Reconnects: 1},
		&Forwarding{Type: TypeForwarding, Addresses: []LocalAddress{{"tcp", 1, "127.0.0.1:1"}}},
		&Launcher{Type: TypeLauncher, State: LauncherManual, Reason: LauncherNotFound, Name: "potato: friend h", Address: "127.0.0.1:6969"},
		&Launch{Type: TypeLaunch, State: LaunchExited, App: "factorio", Code: new(int)},
		&Launch{Type: TypeLaunch, State: LaunchFailed, App: "factorio", Message: "not found"},
		&TestResult{Type: TypeTest, TCPOK: true, TCPMs: 14, UDPSent: 20, UDPReceived: 20, UDPBigOK: true, UDPAvgMs: 12, UDPJitterMs: 2, Summary: "TCP/HTTP OK (14 ms) · UDP 20/20 received (12 ms avg, 2 ms jitter, 1000B OK)", OK: true},
		&Quality{Type: TypeQuality, State: StateDirect, LatencyMs: 23, IntervalMs: 15000, UDP: []UDPTraffic{{Port: 34197, Sent: 5, Received: 6, Dropped: 1, DialFailures: 2, Flows: 1}}},
		&Peers{Type: TypePeers, Peers: []PeerTraffic{{ID: "aaaa111111", Path: PathDirect, RxBytes: 1, TxBytes: 2}}},
		&Ack{Type: TypeAck, ID: "7", Message: "blocked aaaa", Friend: "aaaa", Warning: "not saved"},
		&Ack{Type: TypeAck, ID: "8", Error: &Error{Code: "unknown-command", Message: "unknown command"}},
		&Stopped{Type: TypeStopped, Error: &Error{Code: "c", Message: "m", Details: json.RawMessage(`{"share":"s"}`)}},
		&Stopped{Type: TypeStopped},
	} {
		b, err := json.Marshal(ev)
		if err != nil {
			t.Fatal(err)
		}
		got, err := Decode(b)
		if err != nil || !reflect.DeepEqual(got, ev) {
			t.Errorf("%s:\n got %#v, %v\nwant %#v", b, got, err, ev)
		}
	}
}

func TestDecodeUnknownAndBroken(t *testing.T) {
	// A newer CLI's event is skipped, not an error.
	if ev, err := Decode([]byte(`{"type":"later","x":1}`)); ev != nil || err != nil {
		t.Errorf("unknown type: %v, %v", ev, err)
	}
	// So is a field this package doesn't know.
	if ev, err := Decode([]byte(`{"type":"waiting","id":"f","later":true}`)); err != nil || ev.(*Waiting).ID != "f" {
		t.Errorf("unknown field: %v, %v", ev, err)
	}
	for _, line := range []string{"", "potato v1", `{"id":"x"}`, `[]`, `{"type":"hosting","invite":7,"hostId":"secret-ish"}`} {
		_, err := Decode([]byte(line))
		if !errors.Is(err, ErrNotEvent) {
			t.Errorf("%q: %v", line, err)
		}
		// The error goes to logs: it must not quote the line.
		if err != nil && line != "" && strings.Contains(err.Error(), line) {
			t.Errorf("%q: the error quotes the line: %v", line, err)
		}
	}
}
