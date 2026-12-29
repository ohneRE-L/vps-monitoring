package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path"
	"sync"
)

var fileChanges sync.Mutex

func openRegular(root *os.Root, name string) (*os.File, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("ожидается обычный файл")
	}
	return root.Open(name)
}

// Publish only after the entire stream has been verified and synced.
// A hard link provides atomic create-if-absent even if the name was taken
// during the transfer. Replacement is allowed only after confirmation.
func storeFile(root *os.Root, name string, src io.Reader, replace bool, verify func(int64) error) error {
	var suffix [16]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return err
	}
	tmp := path.Join(path.Dir(name), ".infrapulse-"+hex.EncodeToString(suffix[:]))
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(tmp)
	written, err := io.Copy(f, src)
	if err == nil && verify != nil {
		err = verify(written)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	fileChanges.Lock()
	defer fileChanges.Unlock()
	if replace {
		return root.Rename(tmp, name)
	}
	return root.Link(tmp, name)
}
