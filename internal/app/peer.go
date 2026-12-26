package app

import (
	"bytes"
	"cmp"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Other machines (decision 0090). Two machines on one network are paired once, with a code one shows and the other
// is given, and from then on each knows the other by its certificate: every call between them is TLS both ways,
// and a caller whose certificate is not a paired machine's gets nothing. A paired machine has the owner's say here
// (it can send a project whose checks are commands this machine runs), so pairing is the one gate.
//
// The daemon listens for other machines only once this one is pairing or paired, on its own port, four above the
// board's. The same port answers a broadcast on UDP with this machine's name and port, never a secret: that is how
// `swairm pair CODE` finds the machine showing the code, and how a paired machine whose address changed is found
// again.

// peerProto is the version of what machines say to each other; two that differ do not move a project.
const peerProto = 1

const (
	pairFor      = 10 * time.Minute // how long a code is good for
	pairTries    = 5                // wrong codes before it is void
	pairAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	pairRounds   = 200_000 // PBKDF2 rounds over the code: a guess costs this much, so 40 bits hold for ten minutes
)

// machinesDir holds what this machine knows of others: its own key and certificate, the machines it is paired
// with, a pairing in progress, where the daemon listens.
func machinesDir() string { return filepath.Join(machineHome(), "machines") }

func peersFile() string   { return filepath.Join(machinesDir(), "peers.json") }
func pairingFile() string { return filepath.Join(machinesDir(), "pairing.json") }
func listenFile() string  { return filepath.Join(machinesDir(), "listen.json") }

// peerPortFor: four above the board's (the development binary's board and MCP take the ones between); 0 stays 0
// for tests.
func peerPortFor(board int) int {
	if board == 0 {
		return 0
	}
	return board + 4
}

func peerPort() int { return peerPortFor(boardPort()) }

// listenInfo is where this machine's daemon listens for other machines.
type listenInfo struct {
	Pid  int `json:"pid"`
	Port int `json:"port"`
}

// listenPort is the port other machines reach this one at: the daemon's when it listens, else the one it would take.
func listenPort() int {
	var l listenInfo
	if readJSON(listenFile(), &l) == nil && alive(l.Pid) && l.Port > 0 {
		return l.Port
	}
	return peerPort()
}

// cleanName keeps a machine's name to lower-case letters, digits and "-", so it is one word in a command.
func cleanName(s string) string {
	var b strings.Builder
	for _, c := range strings.ToLower(strings.TrimSpace(s)) {
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
			b.WriteRune(c)
		case b.Len() > 0 && !strings.HasSuffix(b.String(), "-"):
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-")
}

// hostName is this machine's name on the network, as other machines resolve it.
func hostName() string {
	h, _ := os.Hostname()
	return h
}

// machineName is what other machines call this one: machine_name, else the host's name up to its first dot.
func machineName() string {
	if n := cleanName(machineConfig().MachineName); n != "" {
		return n
	}
	h, _, _ := strings.Cut(hostName(), ".")
	if n := cleanName(h); n != "" {
		return n
	}
	return "machine"
}

// ---- this machine's identity ----

type identity struct {
	cert tls.Certificate
	fp   string // the certificate's fingerprint: what a paired machine knows this one by
}

var (
	idMu    sync.Mutex
	idByDir = map[string]*identity{}
)

func fingerprint(der []byte) string {
	s := sha256.Sum256(der)
	return hex.EncodeToString(s[:])
}

// machineIdentity is this machine's key and self-signed certificate, made on first use and kept in the machine's
// home. Nothing signs it: a paired machine pins its fingerprint.
func machineIdentity() (*identity, error) {
	dir := machinesDir()
	idMu.Lock()
	defer idMu.Unlock()
	if id := idByDir[dir]; id != nil {
		return id, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	keyF, certF := filepath.Join(dir, "key.pem"), filepath.Join(dir, "cert.pem")
	var id *identity
	err := withLock(filepath.Join(dir, "identity.lock"), func() error {
		c, err := tls.LoadX509KeyPair(certF, keyF)
		if err != nil {
			if c, err = newMachineCert(certF, keyF); err != nil {
				return err
			}
		}
		id = &identity{cert: c, fp: fingerprint(c.Certificate[0])}
		return nil
	})
	if err != nil {
		return nil, err
	}
	idByDir[dir] = id
	return id, nil
}

func newMachineCert(certF, keyF string) (tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	tpl := x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: "swairm"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(100, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, &tpl, &tpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, err
	}
	kb, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return tls.Certificate{}, err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kb})
	if err := os.WriteFile(keyF, keyPEM, 0o600); err != nil {
		return tls.Certificate{}, err
	}
	if err := os.WriteFile(certF, certPEM, 0o644); err != nil {
		return tls.Certificate{}, err
	}
	return tls.X509KeyPair(certPEM, keyPEM)
}

// ---- the machines this one is paired with ----

// Peer is a machine this one is paired with.
type Peer struct {
	Name   string    `json:"name"`
	FP     string    `json:"fp"`    // its certificate's fingerprint: what makes it that machine
	Addrs  []string  `json:"addrs"` // host:port it was reached at, the latest first
	Paired time.Time `json:"paired"`
}

func peers() map[string]Peer {
	var ps map[string]Peer
	_ = readJSON(peersFile(), &ps)
	if ps == nil {
		ps = map[string]Peer{}
	}
	return ps
}

func peerNames() []string {
	var names []string
	for n := range peers() {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// changePeers rewrites the paired machines under their lock.
func changePeers(fn func(ps map[string]Peer)) error {
	if err := os.MkdirAll(machinesDir(), 0o700); err != nil {
		return err
	}
	return withLock(peersFile()+".lock", func() error {
		var ps map[string]Peer
		_ = readJSON(peersFile(), &ps)
		if ps == nil {
			ps = map[string]Peer{}
		}
		fn(ps)
		return writeJSON(peersFile(), ps)
	})
}

// addPeer keeps a machine just paired, under a name no other machine has here: a machine paired again keeps its
// name, another one of the same name gets a number.
func addPeer(name, fp string, addrs []string) (Peer, error) {
	var p Peer
	err := changePeers(func(ps map[string]Peer) {
		name = cmp.Or(cleanName(name), "machine")
		for n, o := range ps {
			if o.FP == fp {
				delete(ps, n)
			}
		}
		for base, i := name, 2; ; i++ {
			if _, taken := ps[name]; !taken {
				break
			}
			name = base + "-" + strconv.Itoa(i)
		}
		p = Peer{Name: name, FP: fp, Addrs: addrs, Paired: time.Now()}
		ps[name] = p
	})
	return p, err
}

// peerNamed finds a paired machine by its name, or by a part of it that only one has.
func peerNamed(want string) (Peer, error) {
	ps := peers()
	if len(ps) == 0 {
		return Peer{}, errors.New("no machine is paired: on the other machine run swairm pair, then here swairm pair CODE")
	}
	want = strings.ToLower(strings.TrimSpace(want))
	if p, ok := ps[want]; ok {
		return p, nil
	}
	var hits []string
	for n := range ps {
		if want != "" && strings.Contains(n, want) {
			hits = append(hits, n)
		}
	}
	sort.Strings(hits)
	if len(hits) == 1 {
		return ps[hits[0]], nil
	}
	if len(hits) > 1 {
		return Peer{}, fmt.Errorf("%q is part of several machines' names: %s", want, strings.Join(hits, ", "))
	}
	return Peer{}, fmt.Errorf("no paired machine %q: the machines are %s", want, strings.Join(peerNames(), ", "))
}

func peerByFP(fp string) (Peer, bool) {
	if fp == "" {
		return Peer{}, false
	}
	for _, p := range peers() {
		if p.FP == fp {
			return p, true
		}
	}
	return Peer{}, false
}

// ---- calling another machine ----

var peerTransports sync.Map // the fingerprint a server must have ("" while pairing: the proof binds it) -> *http.Transport

// peerHTTP is a client that shows this machine's certificate and talks only to the machine whose certificate has
// fingerprint fp.
func peerHTTP(fp string) *http.Client {
	if t, ok := peerTransports.Load(fp); ok {
		return &http.Client{Transport: t.(*http.Transport)}
	}
	cfg := &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS13} // no authority signs these: the fingerprint is checked below
	if id, err := machineIdentity(); err == nil {
		cfg.Certificates = []tls.Certificate{id.cert}
	}
	cfg.VerifyConnection = func(cs tls.ConnectionState) error {
		if len(cs.PeerCertificates) == 0 {
			return errors.New("it showed no certificate")
		}
		if fp != "" && fingerprint(cs.PeerCertificates[0].Raw) != fp {
			return errors.New("it is not the machine this one was paired with")
		}
		return nil
	}
	t := &http.Transport{TLSClientConfig: cfg, DialContext: (&net.Dialer{Timeout: 3 * time.Second}).DialContext,
		MaxIdleConnsPerHost: 4, IdleConnTimeout: time.Minute}
	v, _ := peerTransports.LoadOrStore(fp, t)
	return &http.Client{Transport: v.(*http.Transport)}
}

type peerSeen struct {
	addr string
	err  error
	at   time.Time
}

var peerAt sync.Map // a machine's name -> peerSeen: where it last answered, or that it did not

const (
	reachKeep = 30 * time.Second // an address that answered is used this long without asking again
	reachMiss = 10 * time.Second // a machine that did not answer is not tried again for this long
)

func (p Peer) hello(addr string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+addr+"/hello", nil)
	resp, err := peerHTTP(p.FP).Do(req)
	if err != nil {
		return false
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

// reach is the address p answers at now: the one it last answered at, else each address it is known by, else the
// one it gives when the network is asked (its address changed).
func (p Peer) reach() (string, error) {
	if v, ok := peerAt.Load(p.Name); ok {
		if r := v.(peerSeen); r.err == nil && time.Since(r.at) < reachKeep || r.err != nil && time.Since(r.at) < reachMiss {
			return r.addr, r.err
		}
	}
	for _, a := range p.Addrs {
		if p.hello(a) {
			p.reachedAt(a)
			return a, nil
		}
	}
	for _, f := range findMachines(peerPort(), 1500*time.Millisecond) {
		if f.FP == p.FP && p.hello(f.addr) {
			p.reachedAt(f.addr)
			return f.addr, nil
		}
	}
	err := fmt.Errorf("%s cannot be reached (tried %s): is it on, awake and on this network?", p.Name, strings.Join(p.Addrs, ", "))
	peerAt.Store(p.Name, peerSeen{err: err, at: time.Now()})
	return "", err
}

// reachedAt remembers the address p answered at, and puts it first among the ones kept for it.
func (p Peer) reachedAt(addr string) {
	peerAt.Store(p.Name, peerSeen{addr: addr, at: time.Now()})
	if len(p.Addrs) > 0 && p.Addrs[0] == addr {
		return
	}
	changePeers(func(ps map[string]Peer) {
		cur, ok := ps[p.Name]
		if !ok || cur.FP != p.FP {
			return
		}
		addrs := []string{addr}
		for _, a := range cur.Addrs {
			if a != addr && len(addrs) < 4 {
				addrs = append(addrs, a)
			}
		}
		cur.Addrs = addrs
		ps[p.Name] = cur
	})
}

// do sends one request to p. The caller closes the reply's body.
func (p Peer) do(ctx context.Context, method, path string, body io.Reader, ctype string) (*http.Response, error) {
	addr, err := p.reach()
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, "https://"+addr+path, body)
	if err != nil {
		return nil, err
	}
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	resp, err := peerHTTP(p.FP).Do(req)
	if err != nil {
		peerAt.Delete(p.Name) // the next call looks for it again
		return nil, fmt.Errorf("%s: %v", p.Name, err)
	}
	return resp, nil
}

// replyErr is a reply that is not 200 as an error: the machine's own words.
func replyErr(p Peer, resp *http.Response) error {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	msg := strings.TrimSpace(string(b))
	if resp.StatusCode == http.StatusNotFound && (msg == "" || strings.HasPrefix(msg, "404")) {
		msg = "it does not know this machine (pair them again: swairm pair)"
	}
	return fmt.Errorf("%s: %s", p.Name, cmp.Or(msg, resp.Status))
}

// call sends in as JSON to path on p and reads its JSON reply into out (nil: none wanted).
func (p Peer) call(ctx context.Context, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	resp, err := p.do(ctx, http.MethodPost, path, body, "application/json")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return replyErr(p, resp)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// helloInfo is what a machine says of itself.
type helloInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Proto   int    `json:"proto"`
	Parts   bool   `json:"parts,omitempty"` // it builds a part of a project (decision 0097)
}

func (p Peer) info() (helloInfo, error) {
	var h helloInfo
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	resp, err := p.do(ctx, http.MethodGet, "/hello", nil, "")
	if err != nil {
		return h, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return h, replyErr(p, resp)
	}
	return h, json.NewDecoder(resp.Body).Decode(&h)
}

// ---- finding machines on the network ----

// findReply is a machine's answer to a broadcast: who it is and where it listens. Nothing in it is a secret.
type findReply struct {
	Swairm  string `json:"swairm"`
	Name    string `json:"name"`
	FP      string `json:"fp"`
	Port    int    `json:"port"`
	Pairing bool   `json:"pairing,omitempty"`
	addr    string // host:port it answered from
}

// answerFinds answers each broadcast that asks who is there, until pc is closed.
func answerFinds(pc net.PacketConn, port int) {
	buf := make([]byte, 512)
	for {
		n, from, err := pc.ReadFrom(buf)
		if err != nil {
			return
		}
		var q struct {
			Swairm string `json:"swairm"`
		}
		if json.Unmarshal(buf[:n], &q) != nil || q.Swairm != "find" {
			continue
		}
		id, err := machineIdentity()
		if err != nil {
			continue
		}
		_, pairingNow := openPairing()
		b, _ := json.Marshal(findReply{Swairm: "here", Name: machineName(), FP: id.fp, Port: port, Pairing: pairingNow})
		pc.WriteTo(b, from)
	}
}

// broadcastAddrs are the addresses a broadcast to port goes to: the network's own, and each interface's.
func broadcastAddrs(port int) []string {
	out := []string{net.JoinHostPort("255.255.255.255", strconv.Itoa(port))}
	ifs, _ := net.Interfaces()
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagBroadcast == 0 || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			n, ok := a.(*net.IPNet)
			ip4 := net.IP(nil)
			if ok {
				ip4 = n.IP.To4()
			}
			if ip4 == nil || len(n.Mask) != net.IPv4len {
				continue
			}
			b := make(net.IP, net.IPv4len)
			for k := range b {
				b[k] = ip4[k] | ^n.Mask[k]
			}
			out = append(out, net.JoinHostPort(b.String(), strconv.Itoa(port)))
		}
	}
	return out
}

// findMachines asks who is there and collects the answers for wait: on the network (a broadcast to port), or at the
// addresses to. This machine's own answer is left out.
func findMachines(port int, wait time.Duration, to ...string) []findReply {
	if port == 0 && len(to) == 0 {
		return nil
	}
	pc, err := net.ListenPacket("udp4", ":0")
	if err != nil {
		return nil
	}
	defer pc.Close()
	if len(to) == 0 {
		to = broadcastAddrs(port)
	}
	for _, a := range to {
		if ua, err := net.ResolveUDPAddr("udp4", a); err == nil {
			pc.WriteTo([]byte(`{"swairm":"find","v":1}`), ua)
		}
	}
	own := ""
	if id, err := machineIdentity(); err == nil {
		own = id.fp
	}
	var out []findReply
	seen := map[string]bool{}
	pc.SetReadDeadline(time.Now().Add(wait))
	buf := make([]byte, 1024)
	for {
		n, from, err := pc.ReadFrom(buf)
		if err != nil {
			return out
		}
		var f findReply
		ua, ok := from.(*net.UDPAddr)
		if json.Unmarshal(buf[:n], &f) != nil || f.Swairm != "here" || f.FP == "" || f.FP == own || !ok || seen[f.FP] {
			continue
		}
		seen[f.FP] = true
		f.addr = net.JoinHostPort(ua.IP.String(), strconv.Itoa(f.Port))
		out = append(out, f)
	}
}

// ---- pairing ----

// pairing is a code this machine shows, waiting for the machine that is given it.
type pairing struct {
	Code    string    `json:"code"`
	Expires time.Time `json:"expires"`
	Fails   int       `json:"fails,omitempty"`
}

// openPairing is the pairing this machine waits on, if one is still good.
func openPairing() (pairing, bool) {
	var pg pairing
	if readJSON(pairingFile(), &pg) != nil || pg.Code == "" || time.Now().After(pg.Expires) {
		return pg, false
	}
	return pg, true
}

func newPairCode() string {
	b := make([]byte, 8)
	rand.Read(b)
	for i := range b {
		b[i] = pairAlphabet[int(b[i])%len(pairAlphabet)] // 256 is a multiple of 32: no symbol is likelier
	}
	return string(b)
}

// normCode is a code as typed, without its dash, spaces or case.
func normCode(s string) string {
	return strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(s))
}

func showCode(c string) string {
	if len(c) != 8 {
		return c
	}
	return c[:4] + "-" + c[4:]
}

// pairKey stretches the code, so each guess at it costs pairRounds hashes.
func pairKey(code string) []byte {
	k, _ := pbkdf2.Key(sha256.New, code, []byte("swairm pair v1"), pairRounds, 32)
	return k
}

// pairProof shows that its maker knows the code and which two certificates are pairing: nobody between the two
// machines can make one for a certificate of their own.
func pairProof(key []byte, step, from, to string) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(step + "|" + from + "|" + to))
	return hex.EncodeToString(m.Sum(nil))
}

type pairAsk struct {
	Name  string `json:"name"`
	Host  string `json:"host"`
	Port  int    `json:"port"`
	Proof string `json:"proof"`
}

// servePair answers the machine that was given this one's code: its proof must fit the code and both certificates.
func servePair(w http.ResponseWriter, req *http.Request) {
	fp := peerFPOf(req)
	var in, out pairAsk
	if err := json.NewDecoder(http.MaxBytesReader(w, req.Body, 4<<10)).Decode(&in); err != nil || fp == "" {
		http.Error(w, "name, port and proof are required", http.StatusBadRequest)
		return
	}
	id, err := machineIdentity()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	status := http.StatusOK
	withLock(pairingFile()+".lock", func() error {
		pg, ok := openPairing()
		if !ok {
			status = http.StatusNotFound
			return nil
		}
		key := pairKey(pg.Code)
		if !hmac.Equal([]byte(in.Proof), []byte(pairProof(key, "join", fp, id.fp))) {
			status = http.StatusForbidden
			if pg.Fails++; pg.Fails >= pairTries {
				os.Remove(pairingFile())
			} else {
				writeJSON(pairingFile(), pg)
			}
			return nil
		}
		host, _, _ := net.SplitHostPort(req.RemoteAddr)
		addrs := []string{net.JoinHostPort(host, strconv.Itoa(in.Port))}
		if in.Host != "" && in.Host != host {
			addrs = append(addrs, net.JoinHostPort(in.Host, strconv.Itoa(in.Port)))
		}
		if _, err := addPeer(in.Name, fp, addrs); err != nil {
			status = http.StatusInternalServerError
			return nil
		}
		os.Remove(pairingFile())
		out = pairAsk{Name: machineName(), Host: hostName(), Port: listenPort(), Proof: pairProof(key, "wait", id.fp, fp)}
		return nil
	})
	if status != http.StatusOK {
		http.Error(w, map[int]string{http.StatusNotFound: "no pairing is open here", http.StatusForbidden: "the code does not match"}[status], status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}

// localAddrs are this machine's addresses on its networks, for the owner to type on the other machine.
func localAddrs() []string {
	var out []string
	ifs, _ := net.Interfaces()
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && !n.IP.IsLinkLocalUnicast() {
				out = append(out, n.IP.String())
			}
		}
	}
	return out
}

// cmdPair pairs this machine with another. Without a code it shows one and waits for the machine that is given
// it; with a code it finds the machine showing it (or asks the one at the address) and pairs.
func cmdPair(e *Env, args []string) int {
	switch {
	case len(args) == 0:
		return pairWait(e)
	case len(args) <= 2 && len(normCode(args[0])) == 8 && !strings.HasPrefix(args[0], "-"):
		host := ""
		if len(args) == 2 {
			host = args[1]
		}
		return pairJoin(e, normCode(args[0]), host)
	}
	return e.usage("pair   (shows a code and waits)   ·   pair CODE [ADDRESS]   (on the other machine)")
}

// pairWaitFor is how long `swairm pair` waits for the other machine: under the code's ten minutes and the nine
// and a half an agent's command may take.
var pairWaitFor = 9*time.Minute + 30*time.Second

func pairWait(e *Env) int {
	if _, err := machineIdentity(); err != nil {
		return e.fail(err)
	}
	pg := pairing{Code: newPairCode(), Expires: time.Now().Add(pairFor)}
	if err := writeJSON(pairingFile(), pg); err != nil {
		return e.fail(err)
	}
	before := peers()
	ensureDaemon()
	port := 0
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		var l listenInfo
		if readJSON(listenFile(), &l) == nil && alive(l.Pid) && l.Port > 0 {
			port = l.Port
			break
		}
	}
	if port == 0 {
		os.Remove(pairingFile())
		e.say("NOT LISTENING the swairm daemon does not answer other machines here (swairm daemon --status; its log is %s)", filepath.Join(machineHome(), "daemon.log"))
		return 1
	}
	at := hostName()
	if ips := localAddrs(); len(ips) > 0 {
		at = ips[0]
	}
	code := showCode(pg.Code)
	e.say("PAIRING %s as %s, for %d minutes. On the other machine: swairm pair %s\nIf it finds nothing there: swairm pair %s %s:%d   (macOS may ask to allow swairm on the network: allow it)",
		code, machineName(), int(pairFor.Minutes()), code, code, at, port)
	for end := time.Now().Add(pairWaitFor); time.Now().Before(end); time.Sleep(300 * time.Millisecond) {
		for n, p := range peers() {
			if old, had := before[n]; !had || !old.Paired.Equal(p.Paired) {
				e.say("PAIRED with %s. To build a project there: swairm send %s, in the project's folder", n, n)
				return 0
			}
		}
		if _, open := openPairing(); !open {
			e.say("CLOSED the code was not used in time, or was wrong %d times. swairm pair shows a new one", pairTries)
			return 1
		}
	}
	os.Remove(pairingFile())
	e.say("EXPIRED nobody paired. swairm pair shows a new code")
	return 1
}

// certOf is the fingerprint of the certificate the machine at addr shows.
func certOf(addr string) (string, error) {
	cfg := &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS13}
	if id, err := machineIdentity(); err == nil {
		cfg.Certificates = []tls.Certificate{id.cert}
	}
	c, err := tls.DialWithDialer(&net.Dialer{Timeout: 3 * time.Second}, "tcp", addr, cfg)
	if err != nil {
		return "", err
	}
	defer c.Close()
	cs := c.ConnectionState()
	if len(cs.PeerCertificates) == 0 {
		return "", errors.New("it showed no certificate")
	}
	return fingerprint(cs.PeerCertificates[0].Raw), nil
}

func pairJoin(e *Env, code, host string) int {
	id, err := machineIdentity()
	if err != nil {
		return e.fail(err)
	}
	var cands []string
	if host != "" {
		if _, _, err := net.SplitHostPort(host); err != nil {
			host = net.JoinHostPort(host, strconv.Itoa(peerPort()))
		}
		cands = []string{host}
	} else {
		for _, f := range findMachines(peerPort(), 2*time.Second) {
			if f.Pairing {
				cands = append(cands, f.addr)
			}
		}
		if len(cands) == 0 {
			e.say("NOT FOUND no machine on this network shows a code. On the other machine: swairm pair (it prints the code and its address), then here: swairm pair CODE ADDRESS")
			return 1
		}
	}
	key := pairKey(code)
	why := ""
	for _, addr := range cands {
		fp, err := certOf(addr)
		if err != nil {
			why = addr + ": " + err.Error()
			continue
		}
		b, _ := json.Marshal(pairAsk{Name: machineName(), Host: hostName(), Port: listenPort(), Proof: pairProof(key, "join", id.fp, fp)})
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+addr+"/pair", bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		resp, err := peerHTTP(fp).Do(req)
		if err != nil {
			cancel()
			why = addr + ": " + err.Error()
			continue
		}
		var out pairAsk
		ok := resp.StatusCode == http.StatusOK && json.NewDecoder(resp.Body).Decode(&out) == nil
		if !ok {
			msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<10))
			why = addr + ": " + cmp.Or(strings.TrimSpace(string(msg)), resp.Status)
		}
		resp.Body.Close()
		cancel()
		if !ok {
			continue
		}
		if !hmac.Equal([]byte(out.Proof), []byte(pairProof(key, "wait", fp, id.fp))) {
			e.say("REFUSED %s answered without knowing the code: nothing was paired", addr)
			return 1
		}
		addrs := []string{addr}
		if h, port, _ := net.SplitHostPort(addr); out.Host != "" && out.Host != h {
			addrs = append(addrs, net.JoinHostPort(out.Host, port))
		}
		p, err := addPeer(out.Name, fp, addrs)
		if err != nil {
			return e.fail(err)
		}
		ensureDaemon() // this machine listens for the other from now on
		e.say("PAIRED with %s (%s). To build a project there: swairm send %s, in the project's folder", p.Name, addr, p.Name)
		return 0
	}
	e.say("NOT PAIRED %s. The code is good for %d minutes and %d tries: swairm pair on the other machine shows a new one", cmp.Or(why, "the code did not match"), int(pairFor.Minutes()), pairTries)
	return 1
}

// ---- listening for other machines ----

type peerServer struct {
	srv  *http.Server
	udp  net.PacketConn
	port int
}

// listenHost is the address the machine listener binds: every interface, unless SWAIRM_LISTEN names one (the
// tests stay on this machine).
func listenHost() string { return os.Getenv("SWAIRM_LISTEN") }

// startPeerServer listens for other machines on port (0: any free one), and answers broadcasts on the same port.
func startPeerServer(port int) (*peerServer, error) {
	id, err := machineIdentity()
	if err != nil {
		return nil, err
	}
	ln, err := tls.Listen("tcp", net.JoinHostPort(listenHost(), strconv.Itoa(port)), &tls.Config{
		Certificates: []tls.Certificate{id.cert}, ClientAuth: tls.RequireAnyClientCert, MinVersion: tls.VersionTLS13})
	if err != nil {
		return nil, err
	}
	s := &peerServer{port: ln.Addr().(*net.TCPAddr).Port}
	s.srv = &http.Server{Handler: peerHandler(), ReadHeaderTimeout: 10 * time.Second}
	go s.srv.Serve(ln)
	if pc, err := net.ListenPacket("udp4", net.JoinHostPort(listenHost(), strconv.Itoa(s.port))); err == nil {
		s.udp = pc
		go answerFinds(pc, s.port)
	}
	writeJSON(listenFile(), listenInfo{Pid: os.Getpid(), Port: s.port})
	return s, nil
}

func (s *peerServer) Close() {
	s.srv.Close()
	if s.udp != nil {
		s.udp.Close()
	}
	var l listenInfo
	if readJSON(listenFile(), &l) == nil && l.Pid == os.Getpid() {
		os.Remove(listenFile())
	}
}

// peersWanted: this machine is pairing or paired, so its daemon listens for other machines. One that is neither
// opens no port on the network.
func peersWanted() bool {
	if _, open := openPairing(); open {
		return true
	}
	return len(peers()) > 0
}

// peerLoop has the daemon listen for other machines from the moment this one is pairing or paired, and follow the
// projects that are built on another machine (away.go) and the moves that were cut off (send.go).
func peerLoop(e *Env, stop chan struct{}) {
	var s *peerServer
	said := ""
	last := time.Time{}
	for {
		if s == nil && peersWanted() {
			var err error
			if s, err = startPeerServer(peerPort()); err != nil {
				if s = nil; said != err.Error() {
					said = err.Error()
					e.say("%s MACHINES not served: %v", time.Now().Format(time.RFC3339), err)
				}
			} else {
				e.say("%s MACHINES served on port %d as %s", time.Now().Format(time.RFC3339), s.port, machineName())
			}
		}
		if time.Since(last) >= awayEvery {
			last = time.Now()
			followAway(e)
		}
		select {
		case <-stop:
			if s != nil {
				s.Close()
			}
			return
		case <-time.After(2 * time.Second):
		}
	}
}

type peerKey struct{}

// peerFPOf is the fingerprint of the certificate a caller showed.
func peerFPOf(req *http.Request) string {
	if req.TLS == nil || len(req.TLS.PeerCertificates) == 0 {
		return ""
	}
	return fingerprint(req.TLS.PeerCertificates[0].Raw)
}

// callerOf is the paired machine that sent req.
func callerOf(req *http.Request) Peer {
	p, _ := req.Context().Value(peerKey{}).(Peer)
	return p
}

// peerHandler answers other machines. Only /pair is open to a machine that is not paired, and it answers only the
// one that proves it has the code; everything else is for a paired machine, and anyone else gets 404.
func peerHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /pair", servePair)
	mux.HandleFunc("GET /hello", func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(helloInfo{Name: machineName(), Version: Version, Proto: peerProto, Parts: true})
	})
	mux.HandleFunc("POST /run", serveRun)       // one swairm command in a project that is built here (away.go)
	mux.HandleFunc("POST /pull", servePull)     // what a machine that follows a project needs: its base, its notifications
	mux.HandleFunc("POST /bundle", serveBundle) // the base's commits the asker lacks
	mux.HandleFunc("POST /base", serveBase)     // commits made on the asker's checkout, onto the base here
	mux.HandleFunc("POST /offer", serveOffer)   // may a project come here, and what of it is here already (send.go)
	mux.HandleFunc("POST /import", serveImport)
	mux.HandleFunc("POST /start", serveStart)
	mux.HandleFunc("POST /pack", servePack)
	mux.HandleFunc("POST /release", serveRelease)
	mux.HandleFunc("POST /abort", serveAbort)
	mux.HandleFunc("GET /moved", serveMoved)
	mux.Handle("/board/", http.StripPrefix("/board", boardHandler())) // the board's own API, for a project built here
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/pair" {
			p, ok := peerByFP(peerFPOf(req))
			if !ok {
				http.NotFound(w, req)
				return
			}
			req = req.WithContext(context.WithValue(req.Context(), peerKey{}, p))
		}
		mux.ServeHTTP(w, req)
	})
}

// ---- swairm machines ----

// cmdMachines lists the paired machines, each with whether it answers and the projects it builds or sent here;
// forget NAME ends a pairing.
func cmdMachines(e *Env, args []string) int {
	if len(args) == 2 && args[0] == "forget" {
		p, err := peerNamed(args[1])
		if err != nil {
			return e.fail(err)
		}
		on, _ := projectsWith(p.Name)
		if len(on) > 0 {
			e.say("REFUSED %s builds %s: bring it back first (swairm send here, in its folder), or take it back as it was sent (swairm send here --lost)", p.Name, strings.Join(on, ", "))
			return 1
		}
		if err := changePeers(func(ps map[string]Peer) { delete(ps, p.Name) }); err != nil {
			return e.fail(err)
		}
		peerAt.Delete(p.Name)
		e.say("FORGOT %s: it gets no answer from this machine any more. Forget this machine there too: swairm machines forget %s", p.Name, machineName())
		return 0
	}
	if len(args) > 0 {
		return e.usage("machines [forget NAME]")
	}
	ps := peers()
	if len(ps) == 0 {
		e.say("NONE paired. This machine is %s. On the other machine: swairm pair (it shows a code), then here: swairm pair CODE", machineName())
		return 0
	}
	e.say("THIS %s, port %d", machineName(), listenPort())
	type row struct {
		p    Peer
		line string
	}
	rows := make([]row, 0, len(ps))
	var wg sync.WaitGroup
	for _, n := range peerNames() {
		rows = append(rows, row{p: ps[n]})
	}
	for i := range rows {
		wg.Add(1)
		go func(r *row) {
			defer wg.Done()
			h, err := r.p.info()
			switch {
			case err != nil:
				r.line = "UNREACHABLE " + r.p.Name + " (" + strings.Join(r.p.Addrs, ", ") + ")"
			case h.Proto != peerProto:
				r.line = fmt.Sprintf("OLD %s swairm %s: it and this machine (%s) cannot move a project until both run the same release", r.p.Name, h.Version, Version)
			default:
				addr, _ := r.p.reach()
				r.line = fmt.Sprintf("OK %s %s swairm %s", r.p.Name, addr, h.Version)
			}
			on, forIt := projectsWith(r.p.Name)
			if len(on) > 0 {
				r.line += " · builds " + strings.Join(on, ", ")
			}
			if len(forIt) > 0 {
				r.line += " · built here for it: " + strings.Join(forIt, ", ")
			}
		}(&rows[i])
	}
	wg.Wait()
	for _, r := range rows {
		e.say("%s", r.line)
	}
	return 0
}
