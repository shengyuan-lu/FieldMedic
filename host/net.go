package host

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
)

var tcpStates = map[string]string{
	"01": "ESTABLISHED", "02": "SYN_SENT", "03": "SYN_RECV", "04": "FIN_WAIT1", "05": "FIN_WAIT2",
	"06": "TIME_WAIT", "07": "CLOSE", "08": "CLOSE_WAIT", "09": "LAST_ACK", "0A": "LISTEN", "0B": "CLOSING",
}

// Connections reads the TCP tables of init's network namespace, which with the
// host's PID namespace is the host's, not the container's.
func (*Live) Connections(ctx context.Context) ([]Conn, error) {
	owners := socketOwners(ctx)
	var out []Conn
	for _, name := range []string{"/proc/1/net/tcp", "/proc/1/net/tcp6"} {
		f, err := os.Open(name)
		if err != nil {
			if name == "/proc/1/net/tcp" {
				return nil, err
			}
			continue // no IPv6
		}
		conns, err := parseTCP(f, owners)
		f.Close()
		if err != nil {
			return nil, err
		}
		out = append(out, conns...)
	}
	return out, nil
}

type owner struct {
	pid  int
	name string
}

// socketOwners maps socket inodes to the processes that hold them.
func socketOwners(ctx context.Context) map[string]owner {
	out := map[string]owner{}
	ids, _ := pids()
	for _, pid := range ids {
		if ctx.Err() != nil {
			break
		}
		dir := fmt.Sprintf("/proc/%d/fd", pid)
		fds, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		var name string
		for _, fd := range fds {
			target, _ := os.Readlink(dir + "/" + fd.Name())
			if inode, ok := strings.CutPrefix(target, "socket:["); ok {
				if name == "" {
					name = comm(pid)
				}
				out[strings.TrimSuffix(inode, "]")] = owner{pid, name}
			}
		}
	}
	return out
}

// parseTCP reads /proc/net/tcp: "sl local rem st ... uid timeout inode", with
// addresses in hex, each 32-bit word in host (little-endian) order.
func parseTCP(r io.Reader, owners map[string]owner) ([]Conn, error) {
	var out []Conn
	s := bufio.NewScanner(r)
	s.Scan() // header
	for s.Scan() {
		f := strings.Fields(s.Text())
		if len(f) < 10 {
			continue
		}
		local, err1 := parseAddr(f[1])
		remote, err2 := parseAddr(f[2])
		if err1 != nil || err2 != nil {
			continue
		}
		c := Conn{Local: local, Remote: remote, State: tcpStates[f[3]]}
		if o, ok := owners[f[9]]; ok {
			c.PID, c.Name = o.pid, o.name
		}
		out = append(out, c)
	}
	return out, s.Err()
}

func parseAddr(s string) (string, error) {
	ip, port, ok := strings.Cut(s, ":")
	if !ok {
		return "", fmt.Errorf("bad address %q", s)
	}
	raw, err := hex.DecodeString(ip)
	if err != nil || len(raw)%4 != 0 {
		return "", fmt.Errorf("bad address %q", s)
	}
	for i := 0; i < len(raw); i += 4 { // each word was printed in host order
		binary.BigEndian.PutUint32(raw[i:], binary.LittleEndian.Uint32(raw[i:]))
	}
	p, err := strconv.ParseUint(port, 16, 16)
	if err != nil {
		return "", err
	}
	return net.JoinHostPort(net.IP(raw).String(), strconv.FormatUint(p, 10)), nil
}
