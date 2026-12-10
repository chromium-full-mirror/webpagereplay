// Copyright 2026 The Chromium Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package webpagereplay

import (
	"encoding/pem"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func writeTestPemCert(t *testing.T, name string, der []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	pemData := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	if err := os.WriteFile(p, pemData, 0600); err != nil {
		t.Fatalf("failed to write temp cert %q: %v", p, err)
	}
	return p
}

func TestLoadCert_SubjectHashOld(t *testing.T) {
	// Expected hashes match `openssl x509 -inform DER -subject_hash_old -noout`
	// for derBytes1 and derBytes2 from certs_test.go.
	tests := []struct {
		name     string
		der      []byte
		wantFile string
	}{
		{name: "derBytes1", der: derBytes1, wantFile: "1935964a.0"},
		{name: "derBytes2", der: derBytes2, wantFile: "ea1cd156.0"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			certPath := writeTestPemCert(t, tt.name+".pem", tt.der)
			got, err := loadCert(certPath)
			if err != nil {
				t.Fatalf("loadCert(%q) unexpected error: %v", certPath, err)
			}
			if got.fileName != tt.wantFile {
				t.Errorf("loadCert(%q) fileName = %q, want %q", certPath, got.fileName, tt.wantFile)
			}
			if !strings.HasPrefix(string(got.pemBytes), "-----BEGIN CERTIFICATE-----") {
				t.Errorf("loadCert(%q) pemBytes missing PEM header", certPath)
			}
		})
	}
}

func TestLoadCert_Errors(t *testing.T) {
	badPem := filepath.Join(t.TempDir(), "bad.pem")
	if err := os.WriteFile(badPem, []byte("not a cert"), 0600); err != nil {
		t.Fatal(err)
	}
	badDer := filepath.Join(t.TempDir(), "badder.pem")
	if err := os.WriteFile(badDer, []byte("-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n"), 0600); err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{filepath.Join(t.TempDir(), "missing.pem"), badPem, badDer} {
		if _, err := loadCert(path); err == nil {
			t.Errorf("loadCert(%q) expected error, got nil", path)
		}
	}
}

func TestAdbInstallRoot_MultipleCerts(t *testing.T) {
	cert1 := writeTestPemCert(t, "cert1.pem", derBytes1)
	cert2 := writeTestPemCert(t, "cert2.pem", derBytes2)

	var calls [][]string
	pushed := map[string]string{}

	inst := &Installer{
		AndroidDeviceId: "SERIAL123",
		runAdb: func(args ...string) (string, error) {
			calls = append(calls, append([]string(nil), args...))
			if len(args) >= 4 && args[2] == "shell" && args[3] == "id" {
				return "0\r\n", nil
			}
			if len(args) >= 5 && args[2] == "shell" && args[3] == "am" && args[4] == "get-current-user" {
				return "0\n", nil
			}
			if len(args) == 5 && args[2] == "push" {
				data, err := os.ReadFile(args[3])
				if err != nil {
					t.Fatalf("pushed local cert %q unreadable: %v", args[3], err)
				}
				pushed[args[4]] = string(data)
			}
			return "", nil
		},
	}

	if err := inst.InstallRoot([]string{cert1, cert2}); err != nil {
		t.Fatalf("InstallRoot failed: %v", err)
	}

	wantCalls := [][]string{
		{"-s", "SERIAL123", "shell", "id", "-u"},
		{"-s", "SERIAL123", "shell", "am", "get-current-user"},
		{"-s", "SERIAL123", "shell", "mkdir", "-p", "/data/misc/user/0/cacerts-added"},
		{"-s", "SERIAL123", "shell", "chown", "system:system", "/data/misc/user/0/cacerts-added"},
		{"-s", "SERIAL123", "shell", "chmod", "755", "/data/misc/user/0/cacerts-added"},
		{"-s", "SERIAL123", "push", "<tmp>/1935964a.0", "/data/misc/user/0/cacerts-added/1935964a.0"},
		{"-s", "SERIAL123", "shell", "chown", "system:system", "/data/misc/user/0/cacerts-added/1935964a.0"},
		{"-s", "SERIAL123", "shell", "chmod", "644", "/data/misc/user/0/cacerts-added/1935964a.0"},
		{"-s", "SERIAL123", "push", "<tmp>/ea1cd156.0", "/data/misc/user/0/cacerts-added/ea1cd156.0"},
		{"-s", "SERIAL123", "shell", "chown", "system:system", "/data/misc/user/0/cacerts-added/ea1cd156.0"},
		{"-s", "SERIAL123", "shell", "chmod", "644", "/data/misc/user/0/cacerts-added/ea1cd156.0"},
		{"-s", "SERIAL123", "shell", "restorecon", "-R", "/data/misc/user/0/cacerts-added"},
	}

	// Normalize the dynamic temp directory in push calls before comparing.
	for _, c := range calls {
		if len(c) == 5 && c[2] == "push" {
			c[3] = "<tmp>/" + filepath.Base(c[3])
		}
	}
	if !reflect.DeepEqual(calls, wantCalls) {
		t.Errorf("adb calls mismatch:\ngot:  %v\nwant: %v", calls, wantCalls)
	}
	for _, remote := range []string{
		"/data/misc/user/0/cacerts-added/1935964a.0",
		"/data/misc/user/0/cacerts-added/ea1cd156.0",
	} {
		if !strings.HasPrefix(pushed[remote], "-----BEGIN CERTIFICATE-----") {
			t.Errorf("expected PEM payload pushed to %q, got %q", remote, pushed[remote])
		}
	}
}

func TestAdbInstallRoot_RequiresRoot(t *testing.T) {
	cert1 := writeTestPemCert(t, "cert1.pem", derBytes1)
	var calls [][]string
	inst := &Installer{
		AndroidDeviceId: "SERIAL123",
		runAdb: func(args ...string) (string, error) {
			calls = append(calls, append([]string(nil), args...))
			return "2000\n", nil
		},
	}

	err := inst.AdbInstallRoot([]string{cert1})
	if err == nil {
		t.Fatal("expected error when device is not rooted, got nil")
	}
	if !strings.Contains(err.Error(), "adb root") {
		t.Errorf("expected error mentioning `adb root`, got: %v", err)
	}
	if len(calls) != 1 {
		t.Errorf("expected only `id -u` call before failing, got %d calls: %v", len(calls), calls)
	}
}

func TestAdbUninstallRoot_ForegroundUser(t *testing.T) {
	cert1 := writeTestPemCert(t, "cert1.pem", derBytes1)
	cert2 := writeTestPemCert(t, "cert2.pem", derBytes2)
	var calls [][]string
	inst := &Installer{
		AndroidDeviceId: "SERIAL123",
		runAdb: func(args ...string) (string, error) {
			calls = append(calls, append([]string(nil), args...))
			if len(args) >= 4 && args[2] == "shell" && args[3] == "id" {
				return "0\n", nil
			}
			if len(args) >= 5 && args[2] == "shell" && args[3] == "am" && args[4] == "get-current-user" {
				return "10\n", nil
			}
			return "", nil
		},
	}

	if err := inst.RemoveRoot([]string{cert1, cert2}); err != nil {
		t.Fatalf("RemoveRoot failed: %v", err)
	}

	wantCalls := [][]string{
		{"-s", "SERIAL123", "shell", "id", "-u"},
		{"-s", "SERIAL123", "shell", "am", "get-current-user"},
		{"-s", "SERIAL123", "shell", "rm", "-f", "/data/misc/user/10/cacerts-added/1935964a.0"},
		{"-s", "SERIAL123", "shell", "rm", "-f", "/data/misc/user/10/cacerts-added/ea1cd156.0"},
	}
	if !reflect.DeepEqual(calls, wantCalls) {
		t.Errorf("adb calls mismatch:\ngot:  %v\nwant: %v", calls, wantCalls)
	}
}
