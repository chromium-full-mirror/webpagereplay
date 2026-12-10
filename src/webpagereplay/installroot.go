// Copyright 2017 The Chromium Authors. All rights reserved.
// Use of this source code is governed by a BSD-style license that can be
// found in the LICENSE file.

package webpagereplay

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

func getCAName() string {
	return "wpr-local"
}

func nssCAName(cert parsedCert, total int) string {
	if total == 1 {
		return getCAName()
	}
	return fmt.Sprintf("%s-%s", getCAName(), strings.TrimSuffix(cert.fileName, ".0"))
}

func getDbPath() string {
	return "sql:" + filepath.Join(os.Getenv("HOME"), ".pki/nssdb")
}

// TODO: Implement root CA installation for platforms other than Linux and Android.
func (i *Installer) InstallRoot(certFiles []string) error {
	if i.AndroidDeviceId != "" {
		Log().Info("Installing test root CA on Android")
		return i.AdbInstallRoot(certFiles)
	}
	if runtime.GOOS != "linux" {
		Log().Info("Root certificate is skipped", "os", runtime.GOOS)
		return nil
	}
	certs, err := loadCerts(certFiles)
	if err != nil {
		return err
	}
	dbPath := getDbPath()
	Log().Info("Attempting to install root certificate(s)", "path", dbPath)

	_ = i.RemoveRoot(certFiles)
	for _, cert := range certs {
		caName := nssCAName(cert, len(certs))
		cmd := exec.Command(i.CertUtilBinaryPath, "-d", dbPath, "-A", "-n", caName, "-t", "C,p,p")
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr

		stdin, err := cmd.StdinPipe()
		if err != nil {
			return err
		}
		if err := cmd.Start(); err != nil {
			return err
		}
		if _, err := stdin.Write(cert.derBytes); err != nil {
			return err
		}
		stdin.Close()
		if err := cmd.Wait(); err != nil {
			return fmt.Errorf("NSS certutil failed: %w", err)
		}
	}

	Log().Info("Root certificate(s) should now be installed for NSS (i.e. Chrome)")
	return nil
}

func (i *Installer) RemoveRoot(certFiles []string) error {
	if i.AndroidDeviceId != "" {
		Log().Info("Uninstalling test root CA on Android")
		return i.AdbUninstallRoot(certFiles)
	}
	if runtime.GOOS != "linux" {
		Log().Info("Root certificate is skipped", "os", runtime.GOOS)
		return nil
	}
	dbPath := getDbPath()
	names := []string{getCAName()}
	if certs, err := loadCerts(certFiles); err == nil {
		for _, cert := range certs {
			if name := nssCAName(cert, len(certs)); name != getCAName() {
				names = append(names, name)
			}
		}
	}
	for _, name := range names {
		Log().Info("Removing root certificate from NSS (i.e. Chrome)", "name", name)
		// Try to delete any existing certificate. We ignore failures since the
		// root might not yet exist.
		cmd := exec.Command(i.CertUtilBinaryPath, "-d", dbPath, "-D", "-n", name)
		cmd.Run()
	}
	return nil
}
