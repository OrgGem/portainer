package networkmaps

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	portainer "github.com/portainer/portainer/api"
)

func exampleBody() Body {
	return Body{
		Version:        1,
		Name:           "Phòng máy",
		EnvironmentIDs: []portainer.EndpointID{1, 10},
		Devices: []device{
			{ID: "sw", Kind: "switch", Name: "Switch", ParentID: "r1", Ports: []port{{"Gi0/1", 120}, {"Gi0/2", 0}}},
			{ID: "r1", Kind: "rack", Name: "Rack", ParentID: "dc", Ports: []port{}},
			{ID: "dc", Kind: "site", Name: "Hà Nội", Note: "Line one\nLine two", Ports: []port{}},
			{ID: "ext", Kind: "external", Name: "Service", Ports: []port{}},
		},
		Links: []cable{
			{ID: "a", From: "device/sw", FromPort: "Gi0/1", To: "1/host", Kind: "fiber", VLAN: 120},
			{ID: "b", From: "1/host", To: "device/ext", Kind: "logical"},
			{ID: "c", From: "device/ext", To: "device/sw", ToPort: "Gi0/2", Kind: "copper"},
			{ID: "d", From: "1/network/aabb", To: "10/container/stale", Kind: "vpn", Label: "VPN", VLAN: 4094},
		},
		Positions: map[string]point{"device/sw": {X: 20, Y: 100000}, "10/host": {}, "10/container/stale": {}},
	}
}

func TestDecodePayload(t *testing.T) {
	want := payload{Access: "private", Body: exampleBody()}
	encoded, err := json.Marshal(want)
	require.NoError(t, err)
	var got payload
	require.NoError(t, decodePayload(strings.NewReader(string(encoded)), &got))
	require.Equal(t, want, got)
	for name, change := range map[string][2]string{
		"duplicate":          {`"revision":0`, `"revision":1,"revision":0`},
		"duplicate nested":   {`"kind":"switch"`, `"k\u0069nd":"site","kind":"switch"`},
		"duplicate position": {`"device/sw":`, `"device/sw":{"x":0,"y":0},"device/sw":`},
		"unknown":            {`"version":1`, `"version":1,"snapshot":[]`},
		"case":               {`"access"`, `"Access"`},
		"missing":            {`"note":"",`, ""},
		"null":               {`"x":0`, `"x":null`},
		"null array":         {`"ports":[]`, `"ports":null`},
		"fraction":           {`"x":0`, `"x":0.5`},
		"invalid bytes":      {`"Switch"`, "\"\xff\""},
		"nesting":            {`"x":0`, `"x":` + strings.Repeat("[", 512) + strings.Repeat("]", 512)},
		"trailing value":     {`}}`, `}}{}`},
	} {
		t.Run(name, func(t *testing.T) {
			invalid := strings.Replace(string(encoded), change[0], change[1], 1)
			require.NotEqual(t, string(encoded), invalid)
			require.Error(t, decodePayload(strings.NewReader(invalid), &payload{}))
		})
	}
}

func TestBodyValidation(t *testing.T) {
	// Physical and logical cycles and unavailable resources are legitimate.
	require.NoError(t, exampleBody().Validate())
	for name, change := range map[string]func(*Body){
		"version":             func(b *Body) { b.Version++ },
		"name":                func(b *Body) { b.Name = "  " },
		"scope":               func(b *Body) { b.EnvironmentIDs = nil },
		"too many hosts":      func(b *Body) { b.EnvironmentIDs = make([]portainer.EndpointID, 33) },
		"duplicate host":      func(b *Body) { b.EnvironmentIDs[1] = 1 },
		"invalid host":        func(b *Body) { b.EnvironmentIDs[1] = 0 },
		"too many devices":    func(b *Body) { b.Devices = make([]device, 201) },
		"duplicate device":    func(b *Body) { b.Devices = append(b.Devices, b.Devices[0]) },
		"device ID":           func(b *Body) { b.Devices[3].ID = "ext/name" },
		"device type":         func(b *Body) { b.Devices[3].Kind = "container" },
		"invalid parent":      func(b *Body) { b.Devices[3].ParentID = "sw" },
		"unknown parent":      func(b *Body) { b.Devices[3].ParentID = "absent" },
		"parent cycle":        func(b *Body) { b.Devices[2].ParentID = "r1" },
		"rack in rack":        func(b *Body) { b.Devices[1].ParentID = "r1" },
		"overlong name":       func(b *Body) { b.Devices[0].Name = strings.Repeat("Đ", 101) },
		"overlong note":       func(b *Body) { b.Devices[0].Note = strings.Repeat("n", 501) },
		"too many ports":      func(b *Body) { b.Devices[0].Ports = make([]port, 65) },
		"duplicate port":      func(b *Body) { b.Devices[0].Ports[1].Name = "Gi0/1" },
		"port vlan":           func(b *Body) { b.Devices[0].Ports[0].VLAN = 4095 },
		"too many cables":     func(b *Body) { b.Links = make([]cable, 501) },
		"duplicate cable":     func(b *Body) { b.Links[1].ID = "a" },
		"cable type":          func(b *Body) { b.Links[1].Kind = "serial" },
		"cable vlan":          func(b *Body) { b.Links[1].VLAN = -1 },
		"control in label":    func(b *Body) { b.Links[0].Label = "a\x00b" },
		"self link":           func(b *Body) { b.Links[0].To = "device/sw" },
		"missing device":      func(b *Body) { b.Links[0].To = "device/ghost" },
		"missing port":        func(b *Body) { b.Links[0].FromPort = "Gi0/8" },
		"occupied port":       func(b *Body) { b.Links[2].ToPort = "Gi0/1" },
		"outside scope":       func(b *Body) { b.Links[0].To = "2/network/abcd" },
		"alias ID":            func(b *Body) { b.Links[0].To = "01/host" },
		"empty docker ID":     func(b *Body) { b.Links[0].To = "1/network/" },
		"invalid docker ID":   func(b *Body) { b.Links[0].To = "1/container/image/tag" },
		"external URI":        func(b *Body) { b.Links[0].To = "https://example.org/" },
		"outside position":    func(b *Body) { b.Positions["2/host"] = point{} },
		"negative coordinate": func(b *Body) { b.Positions["1/host"] = point{-1, 20} },
		"large coordinate":    func(b *Body) { b.Positions["1/host"] = point{0, 100001} },
	} {
		t.Run(name, func(t *testing.T) {
			body := exampleBody()
			change(&body)
			require.Error(t, body.Validate())
		})
	}
}
