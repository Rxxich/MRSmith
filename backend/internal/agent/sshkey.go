package agent

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"mrsmith/internal/nodeproto"
)

// A key of the owner in ~/.ssh/authorized_keys, so password login can go.

// chown is os.Chown; tests on Windows replace it.
var chown = os.Chown

type sshUser struct {
	name, home string
	uid, gid   int
}

func findSSHUser(name string) (*sshUser, error) {
	if !nodeproto.SSHUserRe.MatchString(name) {
		return nil, errors.New("неверное имя пользователя")
	}
	raw, err := os.ReadFile(rooted("/etc/passwd"))
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(string(raw), "\n") {
		f := strings.Split(strings.TrimSpace(line), ":")
		if len(f) != 7 || f[0] != name {
			continue
		}
		u := &sshUser{name: name, home: f[5]}
		var err1, err2 error
		u.uid, err1 = strconv.Atoi(f[2])
		u.gid, err2 = strconv.Atoi(f[3])
		switch {
		case err1 != nil || err2 != nil:
			return nil, fmt.Errorf("запись %s в /etc/passwd не разобрана", name)
		case strings.HasSuffix(f[6], "/nologin") || strings.HasSuffix(f[6], "/false"):
			return nil, fmt.Errorf("пользователь %s не может входить на сервер", name)
		case u.home != "/root" && u.home != "/home/"+name:
			return nil, fmt.Errorf("папка пользователя %s — %s: ключи агент кладёт только в /root и /home", name, u.home)
		case !exists(rooted(u.home)):
			return nil, fmt.Errorf("нет папки %s", u.home)
		}
		return u, nil
	}
	return nil, fmt.Errorf("на сервере нет пользователя %s", name)
}

// AuthorizeKey adds a public key to authorized_keys of a user; added is false
// when it is there already. The folder belongs to the user, so links in it
// are not followed: root would write where they point.
func AuthorizeKey(user, key string) (added bool, err error) {
	line, _, err := nodeproto.ParseSSHKey(key)
	if err != nil {
		return false, err
	}
	u, err := findSSHUser(user)
	if err != nil {
		return false, err
	}
	dir := rooted(u.home + "/.ssh")
	file := filepath.Join(dir, "authorized_keys")
	fi, err := os.Lstat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if err := os.Mkdir(dir, 0o700); err != nil {
			return false, err
		}
		if err := chown(dir, u.uid, u.gid); err != nil {
			return false, err
		}
	case err != nil:
		return false, err
	case !fi.IsDir():
		return false, fmt.Errorf("%s/.ssh — не папка", u.home)
	}
	old := []byte{}
	fi, err = os.Lstat(file)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return false, err
	case !fi.Mode().IsRegular():
		return false, fmt.Errorf("%s/.ssh/authorized_keys — не обычный файл", u.home)
	default:
		if old, err = os.ReadFile(file); err != nil {
			return false, err
		}
	}
	blob := strings.Fields(line)[1]
	for _, l := range strings.Split(string(old), "\n") {
		f := strings.Fields(l)
		if len(f) < 2 || strings.HasPrefix(f[0], "#") {
			continue
		}
		if f[1] == blob {
			return false, nil
		}
		if strings.Contains(l, " "+blob) {
			return false, errors.New("этот ключ уже есть в authorized_keys, но с ограничениями: уберите ту строку на сервере")
		}
	}
	if len(old) > 0 && old[len(old)-1] != '\n' {
		old = append(old, '\n')
	}
	tmp := file + ".mrsmith-tmp"
	_ = os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return false, err
	}
	_, err = f.Write(append(old, line+"\n"...))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = chown(tmp, u.uid, u.gid)
	}
	if err == nil {
		err = os.Rename(tmp, file)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return false, err
	}
	return true, nil
}

// authorizeKey adds the key from the agent's service. Its unit has
// ProtectHome=read-only, so there the agent's own command does the writing,
// in a unit of its own.
func authorizeKey(ctx context.Context, user, key string) (string, error) {
	line, fp, err := nodeproto.ParseSSHKey(key)
	if err != nil {
		return "", err
	}
	added, err := AuthorizeKey(user, line)
	if errors.Is(err, syscall.EROFS) {
		exe, xerr := os.Executable()
		if xerr != nil {
			return "", xerr
		}
		var out string
		out, err = runCmd(ctx, time.Minute, "systemd-run", "--quiet", "--wait", "--collect", "--pipe",
			strings.TrimSuffix(exe, " (deleted)"), "authorize-key", user, line)
		added = !strings.Contains(out, keyThere)
	}
	if err != nil {
		return "", err
	}
	if !added {
		return "у " + user + " он уже есть, " + fp, nil
	}
	return "добавлен для " + user + ", " + fp, nil
}

// keyThere is what "authorize-key" prints for a key that was there.
const keyThere = "already there"

// AuthorizeKeyCommand is "mrsmith-agent authorize-key USER KEY".
func AuthorizeKeyCommand(args []string) (string, error) {
	if len(args) != 2 {
		return "", errors.New("нужны пользователь и ключ")
	}
	added, err := AuthorizeKey(args[0], args[1])
	if err != nil || added {
		return "", err
	}
	return keyThere, nil
}
