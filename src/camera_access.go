package main

import (
	"fmt"
	"net/url"
	"strings"
)

type cameraAccessInput struct {
	Mode         string `json:"accessMode"`
	CredentialID string `json:"credentialId"`
	Username     string `json:"username"`
	Password     string `json:"password"`
}

// Resolve both a saved camera and an unsaved draft without returning secrets to the UI.
func (s *Server) cameraAddressLocked(camera Camera, raw string, access cameraAccessInput) (string, string, error) {
	var previous *url.URL
	if camera.Secret != "" {
		clear, err := unprotectSecret(camera.Secret)
		if err == nil && validRTSP(clear) {
			previous, _ = url.Parse(clear)
		}
	}
	raw = strings.TrimSpace(raw)
	entered := raw != ""
	if raw == "" {
		raw = camera.URL
		if previous != nil {
			raw = previous.String()
		}
	}
	if !validRTSP(raw) {
		return "", "", fmt.Errorf("Gültige RTSP- oder RTSPS-Adresse eingeben")
	}
	address, _ := url.Parse(raw)
	profileID := ""
	switch access.Mode {
	case "", "keep":
		profileID = camera.CredentialID
		if address.User == nil && previous != nil {
			address.User = previous.User
		} else if address.User != nil && entered {
			profileID = ""
		}
		if previous == nil && camera.Secret != "" && address.User == nil && access.Mode == "keep" {
			return "", "", fmt.Errorf("Bisheriger Kamerazugang konnte nicht gelesen werden. Bitte einen Zugang auswählen oder neu eingeben.")
		}
	case "none":
		address.User = nil
	case "profile":
		if access.CredentialID == "" {
			return "", "", fmt.Errorf("Bitte einen gespeicherten Kamerazugang auswählen")
		}
		profile, err := s.selectCredentialProfile(access.CredentialID)
		if err != nil {
			return "", "", err
		}
		profileID = profile.ID
		address.User = url.UserPassword(profile.Username, profile.Password)
	case "custom":
		user := strings.TrimSpace(access.Username)
		if user == "" || len(user) > 128 || strings.ContainsAny(user, ":\r\n") ||
			len(access.Password) > 1024 || strings.ContainsAny(access.Password, "\r\n") {
			return "", "", fmt.Errorf("Gültigen Kamerabenutzer und Passwort eingeben")
		}
		address.User = url.UserPassword(user, access.Password)
	default:
		return "", "", fmt.Errorf("Ungültige Auswahl für den Kamerazugang")
	}
	if !validRTSP(address.String()) {
		return "", "", fmt.Errorf("RTSP-Adresse mit Zugangsdaten ist zu lang")
	}
	return address.String(), profileID, nil
}
