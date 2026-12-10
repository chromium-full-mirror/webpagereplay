// Copyright 2017 The Chromium Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package webpagereplay

import (
	"bytes"
	"crypto/md5"
	"crypto/x509"
	"encoding/binary"
	"encoding/pem"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
)

type Installer struct {
	AndroidDeviceId    string
	AdbBinaryPath      string
	CertUtilBinaryPath string

	// runAdb overrides adb invocation in unit tests. Args exclude the adb binary.
	runAdb func(args ...string) (string, error)
}

type parsedCert struct {
	fileName string
	derBytes []byte
	pemBytes []byte
}

func (i *Installer) adbOutput(args ...string) (string, error) {
	newArgs := args
	if i.AndroidDeviceId != "" {
		newArgs = append([]string{"-s", i.AndroidDeviceId}, args...)
	}
	if i.runAdb != nil {
		return i.runAdb(newArgs...)
	}
	adbBin := i.AdbBinaryPath
	if adbBin == "" {
		adbBin = "adb"
	}
	cmd := exec.Command(adbBin, newArgs...)
	Log().Debug("Running adb command", "args", cmd.Args)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = strings.TrimSpace(stdout.String())
		}
		if detail != "" {
			return stdout.String(), fmt.Errorf("adb %v failed: %w: %s", newArgs, err, detail)
		}
		return stdout.String(), fmt.Errorf("adb %v failed: %w", newArgs, err)
	}
	return stdout.String(), nil
}

func (i *Installer) adb(args ...string) error {
	_, err := i.adbOutput(args...)
	return err
}

func (i *Installer) adbShellOutput(args ...string) (string, error) {
	shellArgs := append([]string{"shell"}, args...)
	return i.adbOutput(shellArgs...)
}

func (i *Installer) adbShell(args ...string) error {
	_, err := i.adbShellOutput(args...)
	return err
}

func (i *Installer) ensureAdbRoot() error {
	out, err := i.adbShellOutput("id", "-u")
	if err != nil {
		return fmt.Errorf("failed to check adb root status: %w", err)
	}
	uid := strings.TrimSpace(out)
	if uid != "0" {
		return fmt.Errorf(
			"installing/removing a root CA on Android requires root privileges (uid=%q); "+
				"run `adb root` on a userdebug/eng build first",
			uid,
		)
	}
	return nil
}

// androidUserCertDir returns the Android User CA store directory for the
// foreground user (read by Conscrypt's TrustedCertificateStore; Chrome trusts
// user-installed CAs here on Android 14+ and entries persist across reboots).
func (i *Installer) androidUserCertDir() string {
	userID := "0"
	if out, err := i.adbShellOutput("am", "get-current-user"); err == nil {
		if n, parseErr := strconv.Atoi(strings.TrimSpace(out)); parseErr == nil && n >= 0 {
			userID = strconv.Itoa(n)
		}
	}
	return fmt.Sprintf("/data/misc/user/%s/cacerts-added", userID)
}

// loadCert reads a PEM certificate and returns its Android Conscrypt filename
// (<subject_hash_old>.0) along with DER and canonical PEM bytes.
//
// OpenSSL's -subject_hash_old is the little-endian uint32 of the first 4 bytes
// of MD5(DER(subject)).
func loadCert(certPath string) (parsedCert, error) {
	data, err := os.ReadFile(certPath)
	if err != nil {
		return parsedCert{}, fmt.Errorf("failed to read cert %q: %w", certPath, err)
	}
	var certBlock *pem.Block
	for rest := data; len(rest) > 0; {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		if block.Type == "CERTIFICATE" {
			certBlock = block
			break
		}
	}
	if certBlock == nil {
		return parsedCert{}, fmt.Errorf("no PEM CERTIFICATE block found in %q", certPath)
	}
	cert, err := x509.ParseCertificate(certBlock.Bytes)
	if err != nil {
		return parsedCert{}, fmt.Errorf("failed to parse X.509 cert %q: %w", certPath, err)
	}
	sum := md5.Sum(cert.RawSubject)
	hash := binary.LittleEndian.Uint32(sum[:4])
	encoded := pem.EncodeToMemory(&pem.Block{
		Type:  "CERTIFICATE",
		Bytes: cert.Raw,
	})
	return parsedCert{
		fileName: fmt.Sprintf("%08x.0", hash),
		derBytes: cert.Raw,
		pemBytes: encoded,
	}, nil
}

func loadCerts(certFiles []string) ([]parsedCert, error) {
	if len(certFiles) == 0 {
		return nil, fmt.Errorf("no certificate files specified")
	}
	certs := make([]parsedCert, 0, len(certFiles))
	for _, p := range certFiles {
		c, err := loadCert(p)
		if err != nil {
			return nil, err
		}
		certs = append(certs, c)
	}
	return certs, nil
}

// AdbInstallRoot installs PEM CA certificates into the Android User CA store
// so Chrome trusts them across reboots on Android 14+. Requires adbd to be
// running as root.
func (i *Installer) AdbInstallRoot(certFiles []string) error {
	certs, err := loadCerts(certFiles)
	if err != nil {
		return err
	}
	if err := i.ensureAdbRoot(); err != nil {
		return err
	}
	certDir := i.androidUserCertDir()
	if err := i.adbShell("mkdir", "-p", certDir); err != nil {
		return err
	}
	if err := i.adbShell("chown", "system:system", certDir); err != nil {
		return err
	}
	if err := i.adbShell("chmod", "755", certDir); err != nil {
		return err
	}

	tmpdir, err := os.MkdirTemp("", "adb_install_root")
	if err != nil {
		return fmt.Errorf("cannot make tempdir: %w", err)
	}
	defer os.RemoveAll(tmpdir)

	for _, c := range certs {
		localPath := filepath.Join(tmpdir, c.fileName)
		if err := os.WriteFile(localPath, c.pemBytes, 0600); err != nil {
			return fmt.Errorf("failed to write temp cert %q: %w", localPath, err)
		}
		remotePath := path.Join(certDir, c.fileName)
		if err := i.adb("push", localPath, remotePath); err != nil {
			return err
		}
		if err := i.adbShell("chown", "system:system", remotePath); err != nil {
			return err
		}
		if err := i.adbShell("chmod", "644", remotePath); err != nil {
			return err
		}
	}

	if err := i.adbShell("restorecon", "-R", certDir); err != nil {
		return err
	}
	return nil
}

// AdbUninstallRoot removes PEM CA certificates from the Android User CA store.
// Requires adbd to be running as root.
func (i *Installer) AdbUninstallRoot(certFiles []string) error {
	certs, err := loadCerts(certFiles)
	if err != nil {
		return err
	}
	if err := i.ensureAdbRoot(); err != nil {
		return err
	}
	certDir := i.androidUserCertDir()
	for _, c := range certs {
		remotePath := path.Join(certDir, c.fileName)
		if err := i.adbShell("rm", "-f", remotePath); err != nil {
			return err
		}
	}
	return nil
}
