package ovpn

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

type EventKind int

const (
	EvState EventKind = iota // State, plus Up when State is CONNECTED
	EvLog
	EvAuth       // credentials are needed: AuthType, Challenge
	EvAuthFailed // the server or key rejected them
	EvExit       // the process ended
)

type Event struct {
	Kind      EventKind
	State     string
	Text      string
	IsError   bool
	AuthType  string // "Auth" or "Private Key"
	Challenge string // one-time-code prompt, if the config asks for one
	Echo      bool
	Up        map[string]string // environment of openvpn's up script
	Remote    string
}

type Options struct {
	Binary string
	RunDir string
	Dev    string
	Config string // sanitised text
	Hook   string // program that is run as "<hook> up-hook <file>"
	// PickRemote, if set, resolves a server name before openvpn connects to it.
	PickRemote func(host string) (string, error)
}

type Process struct {
	cmd    *exec.Cmd
	events chan Event
	done   chan struct{}
	upFile string
	pick   func(host string) (string, error)
	queue  []string // commands; the first one waits for its answer
	serial int
	tries  int // how often the first command was sent
	begun  sync.Once

	mu   sync.Mutex
	conn net.Conn
}

// WriteUpFile is the body of the up hook: it saves the script environment.
func WriteUpFile(path string) error {
	env := map[string]string{}
	for _, kv := range os.Environ() {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	data, err := json.Marshal(env)
	if err != nil {
		return err
	}
	if err := os.WriteFile(path+".tmp", data, 0o600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

var versionRe = regexp.MustCompile(`OpenVPN (\d+)\.(\d+)`)

func version(bin string) (major, minor int) {
	out, _ := exec.Command(bin, "--version").Output() // exits 1 on old versions
	if m := versionRe.FindSubmatch(out); m != nil {
		major, _ = strconv.Atoi(string(m[1]))
		minor, _ = strconv.Atoi(string(m[2]))
	}
	return
}

func Start(o Options) (*Process, error) {
	major, minor := version(o.Binary)
	if major == 0 {
		return nil, errors.New("the openvpn program was not found")
	}
	cfg := filepath.Join(o.RunDir, "active.ovpn")
	up := filepath.Join(o.RunDir, "up.json")
	os.Remove(up)
	if err := os.WriteFile(cfg, []byte(o.Config), 0o600); err != nil {
		return nil, err
	}
	ln, mgmt, err := listenManagement(o.RunDir)
	if err != nil {
		return nil, err
	}

	args := []string{"--config", cfg, "--dev-type", "tun", "--persist-tun",
		"--route-noexec", "--script-security", "2",
		"--up", hookCommand(o.Hook, up),
		"--auth-retry", "interact", "--verb", "3"}
	args = append(args, platformArgs(o.Dev)...)
	args = append(args, mgmt...)
	// openvpn quits on its own if the daemon goes away.
	args = append(args, "--management-client", "--management-hold", "--management-query-passwords")
	if o.PickRemote != nil {
		args = append(args, "--management-query-remote")
	}
	if major > 2 || minor >= 6 {
		// Kernel offload handles packet marks on its own terms, and our loop
		// protection and leak guard depend on them.
		args = append(args, "--disable-dco")
	}
	if major > 2 || minor >= 7 {
		args = append(args, "--dns-updown", "disable")
	}
	p := &Process{cmd: exec.Command(o.Binary, args...), events: make(chan Event, 256),
		done: make(chan struct{}), upFile: up, pick: o.PickRemote}
	stdout, err := p.cmd.StdoutPipe()
	if err != nil {
		ln.Close()
		return nil, err
	}
	p.cmd.Stderr = p.cmd.Stdout
	p.cmd.SysProcAttr = processAttr()
	if err := p.cmd.Start(); err != nil {
		ln.Close()
		return nil, err
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { // until the management link is up, stdout is the only log
		defer wg.Done()
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			p.mu.Lock()
			linked := p.conn != nil
			p.mu.Unlock()
			if !linked {
				line := sc.Text()
				p.events <- Event{Kind: EvLog, Text: line, IsError: strings.Contains(line, "Options error")}
			}
		}
	}()
	go func() {
		defer wg.Done()
		defer ln.Close()
		var conn net.Conn
		for {
			var err error
			if conn, err = ln.Accept(); err != nil {
				return
			}
			if fromProcess(conn, p.cmd.Process.Pid) {
				break
			}
			conn.Close() // someone else on this machine
		}
		p.mu.Lock()
		p.conn = conn
		p.mu.Unlock()
		t := time.AfterFunc(5*time.Second, func() { // should not be needed
			if p.begin() {
				p.send("hold release")
			}
		})
		p.readLoop(conn)
		t.Stop()
		conn.Close()
	}()
	go func() {
		// Wait closes stdout, so let the readers drain it first.
		state, _ := p.cmd.Process.Wait()
		ln.Close()
		wg.Wait()
		close(p.done)
		msg := ""
		if state != nil && !state.Success() {
			msg = state.String()
		}
		p.events <- Event{Kind: EvExit, Text: msg}
		close(p.events)
	}()
	return p, nil
}

func (p *Process) Events() <-chan Event { return p.events }

// begin sends the first commands. This has to wait for openvpn to say that it
// holds: whenever openvpn reads a command it forgets what it was about to tell
// us. If that was the hold, both sides would wait for each other forever.
func (p *Process) begin() (first bool) {
	p.begun.Do(func() {
		first = true
		p.send("log on all")
		p.send("state on")
	})
	return first
}

// send queues a command. The next one goes out when openvpn has answered the
// previous one, because reading it makes openvpn forget an unsent answer.
func (p *Process) send(line string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.conn == nil {
		return
	}
	p.queue = append(p.queue, line)
	if len(p.queue) == 1 {
		p.transmit()
	}
}

func (p *Process) transmit() {
	line := p.queue[0]
	p.serial++
	n := p.serial
	p.tries++
	p.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	fmt.Fprintf(p.conn, "%s\n", line)
	time.AfterFunc(2*time.Second, func() { p.unanswered(n) })
}

// unanswered repeats a command whose answer is missing; without "hold release",
// for example, openvpn would wait forever. To hear it twice does no harm, except for
// signals. After a few times the next command gets its turn.
func (p *Process) unanswered(n int) {
	p.mu.Lock()
	again := len(p.queue) > 0 && n == p.serial && p.tries < 4 && !strings.HasPrefix(p.queue[0], "signal ")
	if again {
		p.transmit()
	}
	p.mu.Unlock()
	if !again {
		p.answered(n)
	}
}

// answered moves on to the next command; n is the one it belongs to, 0 for the
// current one.
func (p *Process) answered(n int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.queue) == 0 || (n != 0 && n != p.serial) {
		return
	}
	p.tries = 0
	if p.queue = p.queue[1:]; len(p.queue) > 0 {
		p.transmit()
	}
}

// ends reports whether line is the last one of the answer to the current command.
func (p *Process) ends(line string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.queue) == 0 || strings.HasPrefix(line, "ERROR:") {
		return len(p.queue) > 0
	}
	if p.queue[0] == "log on all" { // followed by the log so far
		return line == "END"
	}
	return strings.HasPrefix(line, "SUCCESS:")
}

var (
	needRe = regexp.MustCompile(`^Need '([^']+)' (username/password|password)(?: SC:(\d+),(.*))?`)
	failRe = regexp.MustCompile(`^Verification Failed: '([^']+)'`)
)

func (p *Process) readLoop(conn net.Conn) {
	sc := bufio.NewScanner(conn)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		if p.ends(sc.Text()) {
			p.answered(0)
			continue
		}
		kind, body, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		switch kind {
		case ">HOLD":
			p.begin()
			// The number is how long to back off before the next attempt.
			_, n, _ := strings.Cut(body, "release:")
			wait, _ := strconv.Atoi(n)
			time.AfterFunc(time.Duration(min(wait, 60))*time.Second, func() { p.send("hold release") })
		case ">LOG":
			f := strings.SplitN(body, ",", 3)
			if len(f) == 3 {
				p.events <- Event{Kind: EvLog, Text: f[2], IsError: strings.ContainsAny(f[1], "FN")}
			}
		case ">REMOTE":
			f := strings.Split(body, ",")
			if len(f) < 2 || p.pick == nil {
				p.send("remote ACCEPT")
				continue
			}
			go func() {
				ip, err := p.pick(f[0])
				if err != nil {
					p.events <- Event{Kind: EvLog, Text: "RESOLVE: " + err.Error(), IsError: true}
					time.Sleep(3 * time.Second)
					p.send("remote SKIP")
					return
				}
				p.send("remote MOD " + ip + " " + f[1])
			}()
		case ">FATAL":
			p.events <- Event{Kind: EvLog, Text: body, IsError: true}
		case ">STATE":
			f := strings.Split(body, ",")
			if len(f) < 3 {
				continue
			}
			ev := Event{Kind: EvState, State: f[1], Text: f[2]}
			if len(f) > 4 {
				ev.Remote = f[4]
			}
			if ev.State == "CONNECTED" {
				if data, err := os.ReadFile(p.upFile); err == nil {
					json.Unmarshal(data, &ev.Up)
				}
			}
			p.events <- ev
		case ">PASSWORD":
			if m := failRe.FindStringSubmatch(body); m != nil {
				p.events <- Event{Kind: EvAuthFailed, AuthType: m[1]}
			} else if m := needRe.FindStringSubmatch(body); m != nil {
				flags, _ := strconv.Atoi(m[3])
				p.events <- Event{Kind: EvAuth, AuthType: m[1], Challenge: m[4], Echo: flags&1 != 0}
			}
		}
	}
}

var mgmtEscape = strings.NewReplacer(`\`, `\\`, `"`, `\"`)

// Auth answers an EvAuth event. otp is only used with a static challenge.
func (p *Process) Auth(authType, user, pass, otp string, challenge bool) error {
	for _, s := range []string{user, pass, otp} {
		if strings.ContainsAny(s, "\r\n\x00") {
			return errors.New("credentials may not contain line breaks")
		}
	}
	if challenge {
		e := base64.StdEncoding.EncodeToString
		pass = "SCRV1:" + e([]byte(pass)) + ":" + e([]byte(otp))
	}
	if authType == "Auth" {
		p.send(`username "Auth" "` + mgmtEscape.Replace(user) + `"`)
	}
	p.send(`password "` + authType + `" "` + mgmtEscape.Replace(pass) + `"`)
	return nil
}

// Restart makes openvpn reconnect, e.g. after resume from sleep.
func (p *Process) Restart() { p.send("signal SIGUSR1") }

// Stop ends the process and returns once it is gone. Events keep flowing until
// the channel closes, so the reader must stay active.
func (p *Process) Stop() {
	p.terminate()
	select {
	case <-p.done:
	case <-time.After(6 * time.Second):
		p.cmd.Process.Kill()
		<-p.done
	}
}
