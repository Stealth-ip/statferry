package unifi

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"statferry/internal/identity"
)

func TestReplyRejectionClassesAreStaticAndFailClosed(t *testing.T) {
	record := identity.Record{InformURL: controller, Session: identity.Session{Adopted: true, Key: adoptedKey, Mode: identity.GCM, ConfigVersion: "known"}}
	const untrusted = "fixture-private-marker"
	makeAssignment := func(cfg, version string) string {
		b, e := json.Marshal(map[string]any{"_type": "setparam", "cfgversion": version, "system_cfg": cfg})
		if e != nil {
			t.Fatal(e)
		}
		return string(b)
	}
	for _, tc := range []struct {
		name, body  string
		class       replyFailureClass
		slotAllowed bool
	}{
		{"json", "{" + untrusted, replyJSON, true},
		{"destination", `{"_type":"noop","uri":"https://` + untrusted + `.invalid"}`, replyDestination, true},
		{"cfgversion", `{"_type":"noop","cfgversion":"` + strings.Repeat(untrusted, 10) + `"}`, replyConfigVersion, true},
		{"type", `{"_type":"` + untrusted + `"}`, replyType, true},
		{"command", `{"_type":"cmd","cmd":"` + untrusted + `"}`, replyCommand, true},
		{"command key", `{"_type":"cmd","cmd":"adopt","key":"` + untrusted + `"}`, replyCommandKey, true},
		{"management key", `{"_type":"setparam","mgmt_cfg":"authkey=` + untrusted + `"}`, replyManagementKey, true},
		{"management version", `{"_type":"setparam","mgmt_cfg":"cfgversion=` + strings.Repeat(untrusted, 10) + `"}`, replyManagementVersion, true},
		{"management AES", `{"_type":"setparam","mgmt_cfg":"use_aes_gcm=` + untrusted + `"}`, replyManagementAES, true},
		{"management destination", `{"_type":"setparam","mgmt_cfg":"inform_url=https://` + untrusted + `.invalid"}`, replyManagementDestination, true},
		{"management duplicate", `{"_type":"setparam","mgmt_cfg":"cfgversion=one\ncfgversion=two"}`, replyManagementDuplicate, true},
		{"GCM downgrade", `{"_type":"setparam","mgmt_cfg":"use_aes_gcm=false"}`, replyGCMDowngrade, true},
		{"WAN JSON", makeAssignment("{"+untrusted, "desired"), replyWANJSON, true},
		{"WAN missing ID", makeAssignment(`{"udapi":{"interfaces":[{"status":{"comment":"`+untrusted+`"}}]}}`, "desired"), replyWANInterfaceID, true},
		{"WAN duplicate ID", makeAssignment(`{"udapi":{"interfaces":[{"identification":{"id":"eth0"}},{"identification":{"id":"eth0"}}]}}`, "desired"), replyWANInterfaceID, true},
		{"WAN extra role", makeAssignment(`{"udapi":{"interfaces":[{"identification":{"id":"eth0"},"status":{"enabled":true,"comment":"WAN2"}}]}}`, "desired"), replyWANExtraRole, true},
		{"WAN invalid primary", makeAssignment(`{"udapi":{"interfaces":[{"identification":{"id":"`+untrusted+`","type":"ethernet"},"status":{"enabled":true,"comment":"WAN"}}]}}`, "desired"), replyWANPrimary, true},
		{"WAN duplicate primary", makeAssignment(`{"udapi":{"interfaces":[{"identification":{"id":"eth4","type":"ethernet"},"status":{"enabled":true,"comment":"WAN"}},{"identification":{"id":"eth6","type":"ethernet"},"status":{"enabled":true,"comment":"WAN"}}]}}`, "desired"), replyWANDuplicate, true},
		{"WAN missing primary", makeAssignment(`{"udapi":{"interfaces":[]}}`, "desired"), replyWANMissing, true},
		{"WAN disallowed slot", makeAssignment(virtualAssignment, "desired"), replyWANSlot, false},
		{"WAN empty version", makeAssignment(virtualAssignment, ""), replyWANVersion, true},
		{"WAN unchanged version", makeAssignment(virtualAssignment, "known"), replyWANVersion, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			next, err := nextSessionWithWAN(record, []byte(tc.body), 5, func(n int) bool { return tc.slotAllowed })
			var rejected replyRejection
			if !errors.Is(err, errReply) || !errors.As(err, &rejected) || rejected.class != tc.class || next != record.Session {
				t.Fatalf("reply classification or state preservation failed: %v", err)
			}
			if err.Error() != errReply.Error()+": "+string(tc.class) || strings.Contains(err.Error(), untrusted) || strings.Contains(err.Error(), adoptedKey) {
				t.Fatal("rejection leaked input")
			}
		})
	}
}
