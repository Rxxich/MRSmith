package agent

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"mrsmith/internal/nodeproto"
)

// The cleanup frees disk the safe way: the apt package cache, the journal
// older than a week, rotated logs older than a week and old temp files. On
// request it also removes unused packages (old kernels included), Docker
// images no container uses, and drops the page cache. Logs of the node have
// their own retention and are left alone.

const keepLogs = 7 * 24 * time.Hour

// rotatedRe matches log archives logrotate leaves: x.log.1, x.2.gz, x.old.
var rotatedRe = regexp.MustCompile(`(\.[0-9]+(\.gz|\.xz|\.zst)?|\.gz|\.xz|\.zst|\.old)$`)

func freeDisk() int64 {
	total, used := diskUsage(rootDir)
	return int64(total) - int64(used)
}

// freed says how much a step gave back, by the free space before and after.
func freed(before int64) string {
	d := freeDisk() - before
	if d < 1<<20 {
		return "почти ничего"
	}
	return "освобождено " + mbText(uint64(d))
}

func mbText(b uint64) string {
	if b >= 10<<30 {
		return fmt.Sprintf("%.0f ГБ", float64(b)/(1<<30))
	}
	if b >= 1<<30 {
		return fmt.Sprintf("%.1f ГБ", float64(b)/(1<<30))
	}
	return fmt.Sprintf("%d МБ", b>>20)
}

func (a *Agent) cleanup(ctx context.Context, sp *nodeproto.CleanupSpec, st *stepper) error {
	if sp == nil {
		sp = &nodeproto.CleanupSpec{}
	}
	_, hasDocker := lookPath("docker")
	// Packages first: any apt run rebuilds its index (about 90 MB) that
	// "apt-get clean" removes, so the cache goes after it.
	var steps [][2]string
	if sp.Packages {
		steps = append(steps, [2]string{"packages", "Ненужные пакеты и старые ядра"})
	}
	steps = append(steps, [2]string{"apt", "Кэш пакетов apt"})
	steps = append(steps, [2]string{"journal", "Журнал systemd старше недели"}, [2]string{"logs", "Старые архивы логов"}, [2]string{"tmp", "Временные файлы"})
	if sp.Docker {
		steps = append(steps, [2]string{"docker", "Неиспользуемые образы Docker"})
	}
	if sp.Caches {
		steps = append(steps, [2]string{"memory", "Кэш файлов в памяти"})
	}
	st.plan(steps...)
	start := freeDisk()

	if sp.Packages {
		if err := st.do("packages", func() (string, error) {
			b := freeDisk()
			out, err := runCmd(ctx, 15*time.Minute, "apt-get", append(aptOpts, "autoremove", "--purge")...)
			if err != nil {
				return "", err
			}
			n := strings.Count(out, "\nRemoving ") + strings.Count(out, "\nPurging configuration files for ")
			if strings.HasPrefix(out, "Removing ") {
				n++
			}
			if n == 0 {
				return "лишних пакетов нет", nil
			}
			return fmt.Sprintf("пакетов: %d, %s", n, freed(b)), nil
		}); err != nil {
			return err
		}
	}
	if err := st.do("apt", func() (string, error) {
		b := freeDisk()
		if _, err := runCmd(ctx, 5*time.Minute, "apt-get", "clean"); err != nil {
			return "", err
		}
		return freed(b), nil
	}); err != nil {
		return err
	}
	if err := st.do("journal", func() (string, error) {
		b := freeDisk()
		if _, err := runCmd(ctx, 2*time.Minute, "journalctl", "--vacuum-time=7d"); err != nil {
			return "", err
		}
		return freed(b), nil
	}); err != nil {
		return err
	}
	if err := st.do("logs", func() (string, error) {
		n, size := removeOldLogs(time.Now())
		if n == 0 {
			return "старых архивов нет", nil
		}
		return fmt.Sprintf("файлов: %d, %s", n, mbText(uint64(size))), nil
	}); err != nil {
		return err
	}
	if err := st.do("tmp", func() (string, error) {
		// The system's own cleanup, run as a unit: the agent's /tmp is private.
		b := freeDisk()
		if _, err := runCmd(ctx, 5*time.Minute, "systemctl", "start", "systemd-tmpfiles-clean.service"); err != nil {
			return "", err
		}
		return freed(b) + " (по правилам системы: /tmp старше 10 дней, /var/tmp — 30)", nil
	}); err != nil {
		return err
	}
	if sp.Docker {
		if err := st.do("docker", func() (string, error) {
			if !hasDocker {
				return "Docker не установлен", errSkip
			}
			b := freeDisk()
			if _, err := runCmd(ctx, 10*time.Minute, "docker", "image", "prune", "-a", "-f"); err != nil {
				return "", err
			}
			_, _ = runCmd(ctx, 5*time.Minute, "docker", "builder", "prune", "-a", "-f")
			return freed(b), nil
		}); err != nil {
			return err
		}
	}
	if sp.Caches {
		if err := st.do("memory", func() (string, error) {
			before := parseMeminfo(bytes.NewReader(readProc("/proc/meminfo")))
			_, _ = runCmd(ctx, 2*time.Minute, "sync")
			if err := os.WriteFile(procRoot+"proc/sys/vm/drop_caches", []byte("3\n"), 0o644); err != nil {
				return "", fmt.Errorf("кэш не сброшен: %v", err)
			}
			_ = os.WriteFile(procRoot+"proc/sys/vm/compact_memory", []byte("1\n"), 0o644)
			after := parseMeminfo(bytes.NewReader(readProc("/proc/meminfo")))
			return fmt.Sprintf("кэш %s → %s; доступно программам %s → %s", mbText(fileCache(before)), mbText(fileCache(after)),
				mbText(before["MemAvailable"]), mbText(after["MemAvailable"])), nil
		}); err != nil {
			return err
		}
	}
	if d := freeDisk() - start; d >= 1<<20 {
		st.output("Всего на диске освобождено " + mbText(uint64(d)))
	}
	return nil
}

// removeOldLogs deletes rotated log archives older than a week. The journal
// has its own cleanup, and the node's logs keep the days set at install.
func removeOldLogs(now time.Time) (n int, size int64) {
	skip := map[string]bool{rooted("/var/log/journal"): true, rooted(containerLogs): true}
	if s := readNodeState(); s != nil && s.LogDir != "" {
		skip[rooted(s.LogDir)] = true
	}
	_ = filepath.WalkDir(rooted("/var/log"), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if skip[p] {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || !rotatedRe.MatchString(d.Name()) {
			return nil
		}
		fi, err := d.Info()
		if err != nil || now.Sub(fi.ModTime()) < keepLogs {
			return nil
		}
		if os.Remove(p) == nil {
			n++
			size += fi.Size()
		}
		return nil
	})
	return n, size
}

// fileCache is the memory the kernel gives back to programs on demand.
func fileCache(m map[string]uint64) uint64 {
	c := m["Cached"] + m["Buffers"] + m["SReclaimable"]
	if sh := m["Shmem"]; sh < c {
		c -= sh
	}
	return c
}

// memoryStatus splits the memory and lists the busiest programs.
func memoryStatus() *nodeproto.MemoryStatus {
	m := parseMeminfo(bytes.NewReader(readProc("/proc/meminfo")))
	ms := &nodeproto.MemoryStatus{
		Total: m["MemTotal"], Available: m["MemAvailable"], Cache: fileCache(m),
		Kernel: m["SUnreclaim"] + m["KernelStack"] + m["PageTables"],
	}
	byName := map[string]*nodeproto.ProcMem{}
	entries, _ := os.ReadDir(procRoot + "proc")
	for _, e := range entries {
		if _, err := strconv.Atoi(e.Name()); err != nil || !e.IsDir() {
			continue
		}
		name, rss := procNameRSS(readProc("/proc/" + e.Name() + "/status"))
		if name == "" || rss == 0 {
			continue // kernel threads have no memory of their own
		}
		p := byName[name]
		if p == nil {
			p = &nodeproto.ProcMem{Name: name}
			byName[name] = p
		}
		p.RSS += rss
		p.N++
	}
	for _, p := range byName {
		ms.Top = append(ms.Top, *p)
	}
	sort.Slice(ms.Top, func(i, j int) bool { return ms.Top[i].RSS > ms.Top[j].RSS })
	if len(ms.Top) > 8 {
		ms.Top = ms.Top[:8]
	}
	return ms
}

func procNameRSS(status []byte) (name string, rss uint64) {
	sc := bufio.NewScanner(bytes.NewReader(status))
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		switch k {
		case "Name":
			name = strings.TrimSpace(v)
		case "VmRSS":
			f := strings.Fields(v)
			if len(f) > 0 {
				n, _ := strconv.ParseUint(f[0], 10, 64)
				rss = n << 10
			}
		}
	}
	return name, rss
}
