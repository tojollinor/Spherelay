package main

import (
	"net/url"
	"testing"
)

func TestCameraAddressEditPreservesOrReplacesCredentials(t *testing.T) {
	s := &Server{dataDir: t.TempDir()}
	profile := CredentialProfile{ID: "access-example", Description: "Recorder", DiscoveryCredentials: DiscoveryCredentials{Username: "profile", Password: "a@b:c"}}
	if err := s.writeCredentialProfiles([]CredentialProfile{profile}); err != nil {
		t.Fatal(err)
	}
	protected, err := protectSecret("rtsp://old:secret@camera.local/original")
	if err != nil {
		t.Fatal(err)
	}
	camera := Camera{URL: "rtsp://camera.local/original", Secret: protected}
	const address = "rtsp://camera.local/new?channel=2"
	for _, tc := range []struct {
		access             cameraAccessInput
		user, password, id string
	}{
		{cameraAccessInput{Mode: "keep"}, "old", "secret", ""},
		{cameraAccessInput{Mode: "profile", CredentialID: profile.ID}, "profile", "a@b:c", profile.ID},
		{cameraAccessInput{Mode: "custom", Username: "custom", Password: "?#@"}, "custom", "?#@", ""},
		{cameraAccessInput{Mode: "none"}, "", "", ""},
	} {
		t.Run(tc.access.Mode, func(t *testing.T) {
			raw, id, err := s.cameraAddressLocked(camera, address, tc.access)
			if err != nil {
				t.Fatal(err)
			}
			u, _ := url.Parse(raw)
			password, _ := u.User.Password()
			if maskURL(raw) != address || u.User.Username() != tc.user || password != tc.password || id != tc.id {
				t.Fatal("address or access was not applied as selected")
			}
		})
	}
}
