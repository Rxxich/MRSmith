package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"mrsmith/internal/nodeproto"
	"mrsmith/internal/version"
)

// maxAgentBinary bounds the download of a build.
const maxAgentBinary = 64 << 20

// selfUpdate puts the panel's build of the agent in place of this one. The
// agent restarts after the panel has heard the job ended.
func (a *Agent) selfUpdate(ctx context.Context, st *stepper) error {
	st.plan(
		[2]string{"download", "Скачивание агента из панели"},
		[2]string{"check", "Проверка SHA-256 и версии"},
		[2]string{"replace", "Замена файла агента"},
		[2]string{"restart", "Перезапуск агента"},
	)
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		return fmt.Errorf("не найден файл агента: %w", err)
	}
	name := "linux-" + runtime.GOARCH
	var bin []byte
	var want string
	if err := st.do("download", func() (string, error) {
		dctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		raw, err := a.client.get(dctx, nodeproto.PathBinary+name+".sha256", 4096)
		if err != nil {
			return "", fmt.Errorf("контрольная сумма: %w", err)
		}
		f := strings.Fields(string(raw))
		if len(f) == 0 || len(f[0]) != 64 {
			return "", errors.New("контрольная сумма: панель ответила не SHA-256")
		}
		want = strings.ToLower(f[0])
		if bin, err = a.client.get(dctx, nodeproto.PathBinary+name, maxAgentBinary); err != nil {
			return "", err
		}
		return fmt.Sprintf("%s, %.1f МБ", name, float64(len(bin))/(1<<20)), nil
	}); err != nil {
		return err
	}
	tmp := filepath.Join(filepath.Dir(exe), ".mrsmith-agent.new")
	var newVer string
	same := false
	if err := st.do("check", func() (string, error) {
		sum := sha256.Sum256(bin)
		if hex.EncodeToString(sum[:]) != want {
			return "", errors.New("SHA-256 не совпадает со своей суммой панели: файл повреждён в пути")
		}
		if cur, err := os.ReadFile(exe); err == nil && bytes.Equal(cur, bin) {
			same = true
			return "уже стоит эта сборка", nil
		}
		if err := os.WriteFile(tmp, bin, 0o755); err != nil {
			return "", err
		}
		out, err := runCmd(ctx, 15*time.Second, tmp, "version")
		if err != nil {
			_ = os.Remove(tmp)
			return "", fmt.Errorf("новая сборка не запускается: %w", err)
		}
		newVer = strings.TrimSpace(out)
		return fmt.Sprintf("%s → %s", version.Version, newVer), nil
	}); err != nil {
		return err
	}
	if same {
		st.skip("replace", "")
		st.skip("restart", "")
		return nil
	}
	if err := st.do("replace", func() (string, error) {
		if err := os.Rename(tmp, exe); err != nil {
			_ = os.Remove(tmp)
			return "", err
		}
		return exe, nil
	}); err != nil {
		return err
	}
	a.replaced.Store(true)
	return st.do("restart", func() (string, error) {
		return "через несколько секунд после отчёта: systemd запустит " + newVer, nil
	})
}
