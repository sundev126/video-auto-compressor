package main

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

const modeBits = os.ModePerm | os.ModeSetuid | os.ModeSetgid | os.ModeSticky

var aclNames = [...]string{"system.posix_acl_access", "system.nfs4_acl", "system.trim_acl", "security.NTACL"}

type filePermissions struct {
	UID, GID int
	Mode     os.FileMode
	ACL      map[string][]byte
}

func openRegularFile(path string) (*os.File, error) {
	f, e := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if e != nil {
		return nil, e
	}
	info, e := f.Stat()
	if e != nil || !info.Mode().IsRegular() {
		f.Close()
		if e != nil {
			return nil, e
		}
		return nil, errors.New("路径不是普通文件")
	}
	return f, nil
}

// A nil value records an absent or unsupported ACL. An empty value is still an attribute.
func readACL(f *os.File, name string) ([]byte, error) {
	fd := int(f.Fd())
	size, e := unix.Fgetxattr(fd, name, nil)
	switch {
	case errors.Is(e, unix.ENODATA), errors.Is(e, unix.ENOTSUP):
		return nil, nil
	case e != nil:
		return nil, fmt.Errorf("读取 %s：%w", name, e)
	}
	value := make([]byte, max(size, 1))
	n, e := unix.Fgetxattr(fd, name, value)
	if e != nil {
		return nil, fmt.Errorf("读取 %s：%w", name, e)
	}
	return value[:n], nil
}

func readPermissions(f *os.File) (filePermissions, error) {
	info, e := f.Stat()
	if e != nil {
		return filePermissions{}, e
	}
	st := info.Sys().(*syscall.Stat_t)
	p := filePermissions{UID: int(st.Uid), GID: int(st.Gid), Mode: info.Mode() & modeBits}
	for _, name := range aclNames {
		value, e := readACL(f, name)
		if e != nil {
			return filePermissions{}, e
		}
		if value != nil {
			if p.ACL == nil {
				p.ACL = make(map[string][]byte)
			}
			p.ACL[name] = value
		}
	}
	return p, nil
}

func (p filePermissions) equal(other filePermissions) bool {
	return p.UID == other.UID && p.GID == other.GID && p.Mode == other.Mode &&
		maps.EqualFunc(p.ACL, other.ACL, bytes.Equal)
}

func (p filePermissions) apply(f *os.File) error {
	info, e := f.Stat()
	if e != nil {
		return e
	}
	st := info.Sys().(*syscall.Stat_t)
	ownerChanged := int(st.Uid) != p.UID || int(st.Gid) != p.GID
	if ownerChanged {
		if e = f.Chown(p.UID, p.GID); e != nil {
			return fmt.Errorf("设置属主 %d:%d：%w", p.UID, p.GID, e)
		}
	}
	// chmod can change both the POSIX ACL mask and the fnOS inheritance flags.
	// Apply ACLs after setting the owner and mode.
	if ownerChanged || info.Mode()&modeBits != p.Mode {
		if e = f.Chmod(p.Mode); e != nil {
			return fmt.Errorf("设置权限位：%w", e)
		}
	}
	for _, name := range aclNames {
		current, e := readACL(f, name)
		if e != nil {
			return e
		}
		wanted, present := p.ACL[name]
		switch {
		case !present && current != nil:
			e = unix.Fremovexattr(int(f.Fd()), name)
		case present && (current == nil || !bytes.Equal(wanted, current)):
			e = unix.Fsetxattr(int(f.Fd()), name, wanted, 0)
		}
		if e != nil {
			return fmt.Errorf("设置 %s：%w", name, e)
		}
	}
	actual, e := readPermissions(f)
	if e != nil {
		return e
	}
	if !p.equal(actual) {
		return errors.New("属主、权限位或 ACL 与原片不一致")
	}
	return f.Sync()
}
