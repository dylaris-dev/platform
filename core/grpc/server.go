package nodegrpc

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/url"
	"strings"

	beamauth "dylaris-pkg/beam/auth"
	"dylaris-pkg/nodeauth"
	pb "dylaris-proto/node"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
	"time"
)

// ErrNodeNotFound is what a NodeLookup returns when Core has no row for the
// token, and the only lookup failure that may lead to an enrolment. Any other
// error is a failure to KNOW: read as "unknown", a database blip sent a node Core
// does have through the cluster-proof door, which mints a second row for it.
var ErrNodeNotFound = errors.New("nodegrpc: no node with that token")

// NodeLookup looks up Nodes by token. A token Core has no row for is
// ErrNodeNotFound (errors.Is), and nothing else may be reported as one.
type NodeLookup interface {
	GetNodeByToken(token string) (*Node, error)
}

// ACLHandshake is the per-node Redis-ACL bootstrap run on every node connect.
// Implemented by *redisacl.Handshake, wired from main (always non-nil).
type ACLHandshake interface {
	EnsureExisting(ctx context.Context, nodeID int, token string) (secretHex string, err error)
	// Enroll redeems an enroll token. owned is false for a platform token (an
	// admin's External node), whose row is born unowned.
	Enroll(ctx context.Context, token, enrollToken, address string) (assignedID string, nodeID int, secretHex string, owned bool, err error)
	EnrollPlatform(ctx context.Context, token, address string) (assignedID string, nodeID int, secretHex string, err error)
	VerifyProof(ctx context.Context, nodeID int, token, proof string) (ok bool, err error)
	VerifyChallenge(ctx context.Context, nodeID int, nonce, response string) (ok bool, err error)
	VerifyClusterProof(token, proof string) bool
	HasSecret(ctx context.Context, nodeID int) (ok bool, err error)
	// NodeKeys returns the node's registered Ed25519 login key and the last key
	// an operator rejected, nil for none. SetNodeKey registers a key the node
	// has just signed a fresh nonce with, only while the row still holds
	// prevKey and prevRejected, and reports whether it landed.
	NodeKeys(ctx context.Context, nodeID int) (key, rejected ed25519.PublicKey, err error)
	SetNodeKey(ctx context.Context, nodeID int, prevKey, prevRejected, key ed25519.PublicKey) (stored bool, err error)
}

// AdmissionChecker gates NEW node registrations (network + join) before enroll,
// and consumes the one-shot join slot after a successful enroll. nil =
// admission off. Satisfied structurally by *services.AdmissionGate.
type AdmissionChecker interface {
	// CheckNewRegistration is a PEEK run in the pre-check, before the enroll
	// token is even validated: is a new registration currently allowed?
	CheckNewRegistration(ctx context.Context, ip net.IP) (allowed bool, reason string, err error)
	// ConsumeJoinSlot is called ONLY after s.acl.Enroll succeeds, so a garbage
	// connection can never burn the one-shot slot before a real device enrolls.
	ConsumeJoinSlot(ctx context.Context) error
}

// peerIP returns the TCP source IP of the gRPC connection (NOT the self-reported
// auth.Ips value and NOT the overlay IP), or nil if it cannot be resolved.
// peerIPString is peerIP as text, empty when the address is unknown. An empty
// value never matches an approval: ConsumeNodeJoinApproval refuses one, so an
// unidentifiable caller cannot be let in by a blank on both sides.
func peerIPString(ctx context.Context) string {
	if ip := peerIP(ctx); ip != nil {
		return ip.String()
	}
	return ""
}

func peerIP(ctx context.Context) net.IP {
	p, ok := peer.FromContext(ctx)
	if !ok || p.Addr == nil {
		return nil
	}
	host, _, err := net.SplitHostPort(p.Addr.String())
	if err != nil {
		return net.ParseIP(p.Addr.String())
	}
	return net.ParseIP(host)
}

// JoinAttempt is one refused connection, as this layer sees it.
//
// Only PeerIP is observed; everything else is what the caller said about itself
// and travels solely so a human can recognise the machine in the panel. The
// struct lives here rather than in models because this package deliberately
// imports neither models nor store - main.go adapts it, the way StoreAdapter
// already does for node lookups.
type JoinAttempt struct {
	NodeToken      string
	PeerIP         string
	PublicIP       string
	PrivateIPs     string
	Hostname       string
	CPUCores       int
	CPUModel       string
	MemoryBytes    int64
	ReleaseVersion string
	Reason         string
	// PresentedKey is nodeauth.KeyFingerprint of the key the connection
	// presented, "" for none.
	PresentedKey string
}

// JoinAttemptRecorder makes a refusal visible and lets an operator undo it.
//
// It replaced RecoveryTokenConsumer, which existed for NODE_RECOVERY_TOKEN: an
// admin-minted token that had to be put in the node's own environment and the
// node restarted. On a Swarm stack that is an edit and a redeploy to re-admit
// one machine, and it could only be started from a screen that never showed the
// node was being refused in the first place. Re-admission is now decided in the
// panel, and nothing is set on the machine.
//
// nil = neither recording nor panel admission, which is what every test that
// does not care wants.
type JoinAttemptRecorder interface {
	RecordJoinAttempt(a JoinAttempt) error
	// ConsumeJoinApproval reports whether an operator has admitted this identity
	// FROM THIS ADDRESS and, when the admission names one, WITH THIS KEY, and
	// closes the door behind it. Bounded because the identity in a refused
	// attempt is self-claimed. An admission that names no key admits only a
	// caller with secretProved: it answered for the secret the row still holds,
	// or the row holds none to answer for.
	ConsumeJoinApproval(nodeToken, peerIP, keyFingerprint string, secretProved bool) (bool, error)
	// ForgetJoinAttempts drops the record once the node is back, so the list is
	// of machines that need attention rather than a history.
	ForgetJoinAttempts(nodeToken string) error
	// RecordAuthenticated stores the socket address of a SUCCESSFUL
	// authentication. The roll-key action binds the admission it arms to it, so
	// it is the observed address, never the self-reported one.
	RecordAuthenticated(nodeID int, peerIP string) error
}

// JoinAttemptFuncs adapts plain functions to JoinAttemptRecorder, so main.go can
// wire the store without this package importing it.
type JoinAttemptFuncs struct {
	Record        func(a JoinAttempt) error
	Consume       func(nodeToken, peerIP, keyFingerprint string, secretProved bool) (bool, error)
	Forget        func(nodeToken string) error
	Authenticated func(nodeID int, peerIP string) error
}

func (f *JoinAttemptFuncs) RecordJoinAttempt(a JoinAttempt) error { return f.Record(a) }
func (f *JoinAttemptFuncs) ConsumeJoinApproval(t, ip, key string, secretProved bool) (bool, error) {
	return f.Consume(t, ip, key, secretProved)
}
func (f *JoinAttemptFuncs) ForgetJoinAttempts(t string) error { return f.Forget(t) }
func (f *JoinAttemptFuncs) RecordAuthenticated(id int, ip string) error {
	return f.Authenticated(id, ip)
}

// Node is a minimal representation used by the gRPC layer.
// Matches the fields needed from models.Node.
type Node struct {
	ID    int
	Token string
	// Owned is a BYON node (owner_id set). It decides whether the node is told
	// Core's Redis address: an owned node reaches Redis through its warp proxy.
	Owned bool
	// PlatformToken is an External node: unowned, enrolled with an admin's
	// platform token (nodes.enrolled_via = platform_token). It holds no
	// CLUSTER_SECRET, so like an owned row it never re-pairs on a cluster proof.
	PlatformToken bool
}

// StoreAdapter wraps any store that has GetNodeByToken returning *models.Node.
type StoreAdapter struct {
	GetByToken func(token string) (id int, owned, platformToken bool, err error)
}

func (a *StoreAdapter) GetNodeByToken(token string) (*Node, error) {
	id, owned, platformToken, err := a.GetByToken(token)
	if err != nil {
		return nil, err
	}
	return &Node{ID: id, Token: token, Owned: owned, PlatformToken: platformToken}, nil
}

// Server implements the NodeService gRPC server.
type Server struct {
	pb.UnimplementedNodeServiceServer
	registry   *Registry
	nodeLookup NodeLookup
	coreID     string
	acl        ACLHandshake
	admission  AdmissionChecker
	joins      JoinAttemptRecorder
	// updateGate refuses or warns a node that has not applied a mandatory
	// update. Set after construction rather than as an eighth positional
	// argument; nil means neither, which is what every test wants.
	updateGate *UpdateGate
	// redisAddr is Core's own configured REDIS_ADDR, handed to every node that
	// authenticates so the node no longer has to be configured with one. Empty
	// names none, which a node reads as "keep what you have".
	redisAddr string
	// publicURL answers with Core's configured core_public_url. A function, not
	// a value: the setting is editable in the panel, and a node that connected
	// before the edit would otherwise be told the old host until Core restarts.
	// nil means the same as an empty answer - the node is told no host.
	publicURL func() string
}

// SetUpdateGate installs the mandatory-update policy. Separate from NewServer so
// the seven-argument constructor does not grow an eighth, and so a test server
// is silent about updates unless it asks not to be.
func (s *Server) SetUpdateGate(g *UpdateGate) { s.updateGate = g }

// SetRedisAddr installs the Redis address nodes are told. Separate from
// NewServer for the same reason as SetUpdateGate.
func (s *Server) SetRedisAddr(addr string) { s.redisAddr = addr }

// SetPublicURLFunc installs the source of Core's public URL. Separate from
// NewServer for the same reason as SetUpdateGate.
func (s *Server) SetPublicURLFunc(f func() string) { s.publicURL = f }

// modpackMirrorHost is the host a node is told to trust for a pack download.
// Every node is told the same one, owned or not: the pack is served from Core's
// public URL, which is the one address a customer's machine can reach.
func (s *Server) modpackMirrorHost() string {
	if s.publicURL == nil {
		return ""
	}
	return MirrorHostFromURL(s.publicURL())
}

// MirrorHostFromURL reduces a configured public URL to the host the node
// compares a download URL against, including the port when one is named. It
// answers "" for anything it cannot read as an absolute http(s) URL, which the
// node reads as "Core names none".
func MirrorHostFromURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	return strings.ToLower(u.Host)
}

// redisAddrFor is the address a node is told. An owned node is told nothing: it
// reaches Redis through its warp proxy, and an internal service name means
// nothing on a customer's machine.
func (s *Server) redisAddrFor(owned bool) string {
	if owned {
		return ""
	}
	return s.redisAddr
}

// NewServer creates a new gRPC server for Node connections.
func NewServer(registry *Registry, lookup NodeLookup, coreID string, acl ACLHandshake, admission AdmissionChecker, joins JoinAttemptRecorder) *Server {
	return &Server{
		registry:   registry,
		nodeLookup: lookup,
		coreID:     coreID,
		acl:        acl,
		admission:  admission,
		joins:      joins,
	}
}

// NodeConnect handles a bidirectional stream from a Node.
// tokenPrefix returns up to the first 8 chars of a token for logging, without
// panicking on short/invalid tokens (e.g. a misconfigured node or a probe).
func tokenPrefix(t string) string {
	if len(t) > 8 {
		return t[:8]
	}
	return t
}

// newChallengeNonce returns a fresh 32-byte random nonce as lowercase hex for the
// per-connection reconnect challenge.
func newChallengeNonce() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// pairingRecheck is how often a live stream asks again whether the login it
// was let in by still stands. Reset pairing and Roll key revoke the login in
// the database and cut the node's Redis ACL, but they run on whichever replica
// took the request and cannot reach a stream on another; each stream noticing
// for itself covers every replica with no signal between them.
var pairingRecheck = 15 * time.Second

// Flow: Node connects → sends NodeAuth → Core validates → stream stays open.
func (s *Server) NodeConnect(stream pb.NodeService_NodeConnectServer) error {
	// Step 1: Wait for auth message (first message must be NodeAuth)
	firstMsg, err := stream.Recv()
	if err != nil {
		return fmt.Errorf("failed to receive auth: %w", err)
	}

	auth := firstMsg.GetAuth()
	if auth == nil {
		_ = stream.Send(&pb.NodeMessage{
			Payload: &pb.NodeMessage_AuthResult{
				AuthResult: &pb.AuthResult{Ok: false, Message: "first message must be NodeAuth"},
			},
		})
		return fmt.Errorf("first message was not NodeAuth")
	}

	// Step 2 + 3: Authenticate + send auth result. Redis ACL is mandatory: every
	// node connect mints/provisions per-node scoped Redis creds and enrolls unknown
	// BYON nodes (with a valid enroll token). There is no OFF path anymore.
	ctx := stream.Context()
	refuse := func(ar *pb.AuthResult) {
		// The reason reaches the node and reached nothing else: every rejection
		// below returns a descriptive error into gRPC, which has no interceptor,
		// so the authority side logged nothing at all. A node locked out of the
		// cluster was undebuggable from Core, and someone probing enroll tokens
		// or challenge responses left no trace. Logged in the closure rather
		// than at the call sites so a future rejection path cannot forget it.
		// Token is prefixed, never whole - it is a credential.
		log.Printf("acl: node auth rejected (%s) for %s from %v", ar.Message, tokenPrefix(auth.NodeToken), peerIP(ctx))
		_ = stream.Send(&pb.NodeMessage{Payload: &pb.NodeMessage_AuthResult{AuthResult: ar}})
	}
	sendFail := func(msg string) { refuse(&pb.AuthResult{Ok: false, Message: msg}) }

	// recordRefusal makes a rejection VISIBLE. sendFail above writes a line to
	// Core's stdout, which dies with the container - so a node hammering the door
	// for six hours left nothing an operator could find, and the panel showed a
	// machine that was simply "offline".
	//
	// Called only for identities Core already knows. An unknown claimant is not
	// approvable (Core will not mint a secret for an identity it has no row for),
	// so listing one would add nothing to act on and would let anyone who can
	// reach this port write rows into that table.
	//
	// Best-effort: a failure to record must never change whether a node is
	// admitted. It is a screen, not a gate.
	// Set once the node has PROVEN it holds the key it presented (below), so a
	// refusal records only a key that signed our nonce: anyone can present a
	// victim's public key, nobody else can sign with it.
	var presentedFingerprint string
	recordRefusal := func(reason string) {
		if s.joins == nil {
			return
		}
		a := JoinAttempt{
			NodeToken:      auth.NodeToken,
			PeerIP:         peerIPString(ctx),
			ReleaseVersion: auth.ReleaseVersion,
			Reason:         reason,
			PresentedKey:   presentedFingerprint,
		}
		if ips := auth.GetIps(); ips != nil {
			a.PublicIP = ips.Public
			a.PrivateIPs = strings.Join(ips.Private, ",")
		}
		if id := auth.GetIdentity(); id != nil {
			a.Hostname = id.Hostname
			a.CPUCores = int(id.CpuCores)
			a.CPUModel = id.CpuModel
			a.MemoryBytes = id.MemoryBytes
		}
		if err := s.joins.RecordJoinAttempt(a); err != nil {
			log.Printf("acl: could not record the refused join for %s: %v", tokenPrefix(auth.NodeToken), err)
		}
	}

	// Mandatory-update gate, BEFORE any lookup or provisioning. A node that is
	// going to be refused should be refused without Core first minting it
	// credentials, and refusing early keeps the reason in one place.
	//
	// The version is self-reported. It can only ever cost this node access or
	// earn it a warning, never grant anything, so nothing is trusted here that
	// should not be - and an unstamped node reports nothing and is admitted.
	verdict := s.updateGate.Check("node", auth.GetReleaseVersion())
	if verdict.Refuse {
		sendFail(verdict.Message)
		return fmt.Errorf("node %s refused: %s", tokenPrefix(auth.NodeToken), verdict.Message)
	}

	// The public key the node presents, if any. Only its shape is judged here:
	// 32 bytes, and not a point of small order, for which a signature can be
	// made without any private key (nodeauth.ValidPublicKey). Whether the caller
	// holds the private half is what the challenge asks, and nothing is stored,
	// and no single-use credential spent, before it answers. An image without
	// key support presents none and is treated as before.
	presented := ed25519.PublicKey(auth.GetNodePublicKey())
	if len(presented) != 0 && !nodeauth.ValidPublicKey(presented) {
		sendFail("malformed node key")
		return fmt.Errorf("acl: node %s presented an unusable key (%d bytes, or a point of small order)", tokenPrefix(auth.NodeToken), len(presented))
	}

	// challenge sends a fresh single-use nonce, so a captured answer cannot be
	// replayed, and returns it with the node's answer. One challenge carries every
	// proof: the node answers with the HMAC of its secret AND the signature of its
	// key, whichever it holds, and each branch below reads the one it trusts.
	challenge := func() (string, *pb.NodeChallengeResponse, error) {
		nonce, err := newChallengeNonce()
		if err != nil {
			sendFail("challenge init failed")
			return "", nil, fmt.Errorf("acl: nonce generation failed for %s: %w", tokenPrefix(auth.NodeToken), err)
		}
		if err := stream.Send(&pb.NodeMessage{Payload: &pb.NodeMessage_Challenge{
			Challenge: &pb.NodeChallenge{Nonce: nonce},
		}}); err != nil {
			return "", nil, fmt.Errorf("failed to send challenge: %w", err)
		}
		respMsg, err := stream.Recv()
		if err != nil {
			return "", nil, fmt.Errorf("failed to receive challenge response: %w", err)
		}
		cr := respMsg.GetChallengeResponse()
		if cr == nil {
			sendFail("challenge response required")
			return "", nil, fmt.Errorf("acl: %s sent no challenge response", tokenPrefix(auth.NodeToken))
		}
		return nonce, cr, nil
	}

	// stillPaired is the last check before a secret leaves Core or the stream is
	// registered. The challenge waits on the node for as long as the stream stays
	// open, and an operator can act in that time: a Reset pairing or a Roll key
	// that lands while a caller holds its answer back must not be undone by the
	// answer. So the row is read again at the end, and the login stands only if
	// the row still holds the key it was proved with (authKey), and, for a login
	// by the secret, if the answer still verifies against the secret the row holds
	// NOW - a Reset empties the row and EnsureExisting mints a new one into it. A
	// secret minted during such a race stays on the row and never reaches the
	// caller.
	stillPaired := func(nodeID int, authKey ed25519.PublicKey, hmacNonce, hmacResp string) (bool, error) {
		if authKey != nil {
			now, _, err := s.acl.NodeKeys(ctx, nodeID)
			if err != nil {
				return false, err
			}
			if !bytes.Equal(now, authKey) {
				return false, nil
			}
		}
		if hmacNonce != "" {
			return s.acl.VerifyChallenge(ctx, nodeID, hmacNonce, hmacResp)
		}
		return true, nil
	}

	var node *Node
	// The node key this stream proved, when it logged in by one; the registry
	// hands a live stream its entry back only for the same key.
	var provedKey ed25519.PublicKey
	// And the nonce and answer its secret proved, when it logged in by that.
	// Together they are what stillPaired re-checks while the stream lives.
	var provedNonce, provedResp string
	{
		address := ""
		if ips := auth.GetIps(); ips != nil {
			address = ips.GetPublic()
		}
		existing, lookErr := s.nodeLookup.GetNodeByToken(auth.NodeToken)
		if lookErr != nil && !errors.Is(lookErr, ErrNodeNotFound) {
			// Core could not tell whether it knows this node, so it must not
			// treat it as new: a node that lost its cached secret and holds
			// CLUSTER_SECRET would be enrolled under a second identity for a
			// database blip, and adopt it at its next start.
			sendFail("node lookup failed")
			return fmt.Errorf("acl: node lookup failed for %s: %w", tokenPrefix(auth.NodeToken), lookErr)
		}
		if lookErr != nil {
			// P0b-5 admission gate: network + join, for NEW registrations only.
			// Runs BEFORE the enroll-token check (network -> join -> enroll token).
			// The known-node branch below is NEVER gated (paired nodes always reconnect).
			if s.admission != nil {
				ip := peerIP(ctx)
				allowed, reason, aerr := s.admission.CheckNewRegistration(ctx, ip)
				if aerr != nil {
					sendFail("admission unavailable")
					return status.Errorf(codes.Internal, "acl: admission check failed for %s: %v", tokenPrefix(auth.NodeToken), aerr)
				}
				if !allowed {
					sendFail(reason)
					return status.Errorf(codes.PermissionDenied, "acl: admission denied (%s) for %s from %v", reason, tokenPrefix(auth.NodeToken), ip)
				}
			}
			// Unknown node. Exactly two ways in, tried in this order:
			//  (1) a single-use enroll token -> the node that token was minted
			//      for: a BYON node bound to the token's owner, or, for a platform
			//      token an admin minted for an External node, an unowned one.
			//      The token row decides which, never the node. This is the ONLY
			//      path that can produce an owned node, and the only way an
			//      unowned node joins without CLUSTER_SECRET.
			//  (2) a valid cluster_proof -> operator-owned platform node
			//      (owner_id NULL), no token needed. This is the pairing spec's
			//      "for platform nodes without an enroll token, a cluster_proof":
			//      a node already holding CLUSTER_SECRET is trusted infrastructure
			//      by definition, and that secret is strictly more powerful than
			//      an enroll token, so demanding both only forces a
			//      deploy -> mint -> redeploy round trip on the operator's own
			//      fleet. A BYON node never holds CLUSTER_SECRET, so (1) stays
			//      the only door for tenants and ownership binding is unchanged.
			// The enroll token wins when both are present: setting it is an
			// explicit request for the node that token was minted for.
			// A node that already HOLDS an identity is never a new node.
			//
			// secret_proof is only ever sent by a node with a cached secret, so
			// an unknown token carrying one means Core has LOST that node's row,
			// not that a machine turned up for the first time. Enrolling it
			// mints an identity the node then refuses to adopt - correctly,
			// because swapping identity at runtime orphans its servers and its
			// scoped Redis users - and it comes back thirty seconds later. That
			// ran on production on 2026-08-31 and left 249 node rows, 119 of
			// them within one hour, while the node stayed down throughout.
			//
			// An enroll or recovery token is the deliberate act that re-opens
			// the door, and it is checked first below, so this only closes the
			// automatic cluster-proof path.
			if auth.SecretProof != "" && auth.EnrollToken == "" {
				// Says what is actually REACHABLE from here, which the first
				// version of this message did not. A recovery token is minted
				// per node, from that node's row in the panel - and the branch
				// we are in is the one where Core has no row for it, so
				// "Reset pairing" points at a screen where the node is not
				// listed. That is a dead end an operator can only leave by
				// touching the node's disk, so the message has to say so.
				const msg = "Core has no record of this node. Re-admission is granted per " +
					"node and cannot be granted for one that is not listed, so clear the cached " +
					"identity on the node (.node_id and .node_secret in its storage directory) " +
					"and restart it; it will pair again. If the node IS listed in the panel, " +
					"admit it from Settings -> Nodes instead - nothing needs setting on the machine."
				sendFail(msg)
				return fmt.Errorf("acl: node %s presents a secret proof for an unknown identity; refusing to mint a new one", tokenPrefix(auth.NodeToken))
			}
			enroll := auth.EnrollToken != ""
			if !enroll && !s.acl.VerifyClusterProof(auth.NodeToken, auth.ClusterProof) {
				sendFail("unknown node and no enroll token or cluster proof")
				return fmt.Errorf("acl: unknown node %s without enroll token or cluster proof", tokenPrefix(auth.NodeToken))
			}
			// The key is proven before the enroll token is spent or a row exists,
			// so a row only ever carries a key that has signed a Core nonce.
			if len(presented) > 0 {
				nonce, cr, cerr := challenge()
				if cerr != nil {
					return cerr
				}
				if !nodeauth.VerifyChallenge(presented, auth.NodeToken, nonce, cr.GetSignature()) {
					sendFail("bad challenge response")
					return fmt.Errorf("acl: unknown node %s could not prove the key it presented", tokenPrefix(auth.NodeToken))
				}
			}
			var assignedID, secretHex string
			var id int
			var owned bool
			var eerr error
			if enroll {
				assignedID, id, secretHex, owned, eerr = s.acl.Enroll(ctx, auth.NodeToken, auth.EnrollToken, address)
			} else {
				assignedID, id, secretHex, eerr = s.acl.EnrollPlatform(ctx, auth.NodeToken, address)
			}
			if eerr != nil {
				sendFail("enrollment failed")
				return fmt.Errorf("acl: enroll failed for %s: %w", tokenPrefix(auth.NodeToken), eerr)
			}
			// The key goes on the row the enrolment just created. A failure is
			// logged rather than refused: it leaves a row with no key, which is
			// every node's state before keys existed, and the node registers the
			// key on its next connect by proving the secret it is handed now.
			// Refusing would strand a spent enroll token and a row whose id the
			// node never learns.
			keyStored := false
			if len(presented) > 0 {
				stored, kerr := s.acl.SetNodeKey(ctx, id, nil, nil, presented)
				if kerr != nil || !stored {
					log.Printf("acl: node %d enrolled, but its key was not stored (stored=%v); it registers it on its next connect: %v", id, stored, kerr)
				}
				keyStored = kerr == nil && stored
			}
			// Consume the one-shot join slot HERE, only after enrollment actually
			// validated the enroll token and created the node - never during the
			// admission pre-check peek (CheckNewRegistration). A garbage connection
			// with an invalid/empty enroll token never reaches this line, so it can
			// no longer burn the one-shot slot before a real device gets a chance.
			// Non-fatal: the node is already enrolled at this point, so a failure
			// here is logged loudly, not surfaced to the caller.
			if s.admission != nil {
				if cerr := s.admission.ConsumeJoinSlot(ctx); cerr != nil {
					log.Printf("acl: node %d (%s): consume one-shot join slot: %v", id, tokenPrefix(assignedID), cerr)
				}
			}
			// The same last check as a known node's login: the key this enrolment
			// stored must still be the row's before its secret and its identity
			// leave Core. Not recorded as a refusal: the only token the caller has
			// shown is one it chose itself, not a row Core knows.
			if keyStored {
				if ok, cerr := stillPaired(id, presented, "", ""); cerr != nil || !ok {
					sendFail("the node's pairing changed during login; connect again")
					return fmt.Errorf("acl: node %d: its pairing changed during its enrolment (re-read error: %v)", id, cerr)
				}
				provedKey = presented
			}
			// Owned as the enrolment created the row, not as the door was knocked
			// on: an enroll token produces an owned node only when it is a
			// tenant's, and the cluster proof always produces a platform one. The
			// same answer the reconnect branch reads off the row later, so a node
			// is told the same Redis address on its first connect as on every
			// one after.
			node = &Node{ID: id, Token: assignedID, Owned: owned, PlatformToken: enroll && !owned}
			ar := &pb.AuthResult{Ok: true, CoreId: s.coreID, AclEnabled: true, NodeSecret: secretHex, AssignedId: assignedID,
				RedisAddr: s.redisAddrFor(owned), ModpackMirrorHost: s.modpackMirrorHost()}
			applyUpdateWarning(ar, verdict)
			if err := stream.Send(&pb.NodeMessage{Payload: &pb.NodeMessage_AuthResult{AuthResult: ar}}); err != nil {
				return fmt.Errorf("failed to send auth result: %w", err)
			}
		} else {
			node = existing
			hasSecret, serr := s.acl.HasSecret(ctx, node.ID)
			if serr != nil {
				sendFail("acl state error")
				return fmt.Errorf("acl: secret-state lookup failed for node %d: %w", node.ID, serr)
			}
			key, rejected, kerr := s.acl.NodeKeys(ctx, node.ID)
			if kerr != nil {
				sendFail("acl state error")
				return fmt.Errorf("acl: key-state lookup failed for node %d: %w", node.ID, kerr)
			}
			if len(presented) > 0 && bytes.Equal(presented, rejected) {
				// An operator moved this key aside (Reset pairing, Roll key or an
				// approval). The node is told so rather than merely refused: it
				// generates a new pair and comes straight back, and the new key is
				// let in only by a cluster proof (a platform node's, never a
				// customer's) or the admission the operator armed.
				refuse(&pb.AuthResult{Ok: false, NodeKeyRejected: true,
					Message: "an operator replaced this node's key; generate a new one and connect again"})
				return fmt.Errorf("acl: node %d presented the key an operator rejected", node.ID)
			}

			// The per-node secret had two jobs and now has one. It USED to be the
			// login as well as the root of the node's service credentials. The
			// login is now the node's own Ed25519 key, the SSH host-key model: Core
			// stores only the public half, so a copy of the database cannot log in
			// as a node. The secret stays the SERVICE secret, unchanged in value:
			// the node's Redis passwords, the heartbeat signature, the beam proofs
			// and the migration token still derive from it.
			//
			// The residual, stated plainly: node_secret_enc decrypts under a key
			// derived from CLUSTER_SECRET, so a database dump plus CLUSTER_SECRET
			// still computes every one of those service credentials. It no longer
			// computes the login.
			//
			// secretLogin: a row that has NEVER held a key still logs in with its
			// secret, the challenge every node answered before keys existed. A row
			// that holds a key, or held one an operator rejected, never accepts it
			// again - that is the downgrade the key login exists to prevent.
			secretLogin := key == nil && rejected == nil && hasSecret
			// The last case is no login: a node that presents no key is admitted
			// only on its secret (ConsumeJoinApproval), so it has to be asked.
			var nonce string
			var cr *pb.NodeChallengeResponse
			if len(presented) > 0 || secretLogin || (key == nil && hasSecret && auth.SecretProof != "") {
				var cerr error
				if nonce, cr, cerr = challenge(); cerr != nil {
					return cerr
				}
			}
			// A presented key must be HELD, on every branch: a row keeps only keys
			// that have signed a nonce, and a bad signature is a refusal an operator
			// can see, recorded exactly where a wrong secret is.
			if len(presented) > 0 && !nodeauth.VerifyChallenge(presented, auth.NodeToken, nonce, cr.GetSignature()) {
				recordRefusal("the node could not prove the key it presented")
				sendFail("bad challenge response")
				return fmt.Errorf("acl: bad key signature for node %d", node.ID)
			}
			presentedFingerprint = nodeauth.KeyFingerprint(presented)
			// storeKey registers the presented key on this row only while the row
			// still holds the keys read above, so two replicas re-pairing one node
			// at once cannot have the later write replace the earlier. Losing to a
			// replica that stored this very key is not a failure: every replica the
			// node dialled checked the same signature.
			storeKey := func() (bool, error) {
				won, err := s.acl.SetNodeKey(ctx, node.ID, key, rejected, presented)
				if err != nil || won {
					return won, err
				}
				now, _, err := s.acl.NodeKeys(ctx, node.ID)
				if err != nil {
					return false, err
				}
				return bytes.Equal(now, presented), nil
			}
			// rehand: give the node its EXISTING service secret on this auth.
			rehand := false
			// authKey is the key this login was proved with, hmacNonce the nonce
			// its secret answered; stillPaired checks both again at the end.
			var authKey ed25519.PublicKey
			hmacNonce := ""
			switch {
			case key != nil && bytes.Equal(presented, key):
				authKey = presented
				// The node proved the key Core holds for it. A node that says it
				// has no cached secret - it sent no secret proof, which a node
				// with one always sends - is handed the one Core already holds.
				//
				// The old rule stays true: Core never re-hands the secret to a bare
				// token holder, and a signer is not one. Nor is a new secret ever
				// minted here. Every Redis password this node and its containers
				// use derives from it, so a new one would make the node recreate
				// its MC containers at its next start and drop every player.
				rehand = auth.SecretProof == ""
			case secretLogin:
				ok, verr := s.acl.VerifyChallenge(ctx, node.ID, nonce, cr.Response)
				if verr != nil || !ok {
					// The node holds a secret and so does Core, and they differ.
					// Core will not re-hand the secret to a bare token holder, so
					// this repeats every thirty seconds until somebody acts - which
					// is exactly why it has to be written down where an operator
					// looks.
					recordRefusal("the node's secret and Core's do not match")
					sendFail("bad challenge response")
					return fmt.Errorf("acl: bad challenge response for node %d", node.ID)
				}
				hmacNonce = nonce
				// Trust on first use, anchored by the secret the node has just
				// proved: from its next connect on, only this key logs it in. A
				// failure to store is not a refusal - the node authenticated
				// exactly as it always has - and the next connect tries again.
				if len(presented) > 0 {
					stored, serr := storeKey()
					switch {
					case serr != nil:
						log.Printf("acl: node %d proved its secret, but registering its key failed; retried on its next connect: %v", node.ID, serr)
					case !stored:
						// Between the read and the write another replica registered
						// a DIFFERENT key for this row. The row now logs in by that
						// key only, and this caller does not hold it.
						recordRefusal("another Core replica registered a different key for this node during its login")
						sendFail("this node's key changed while it logged in; connect again")
						return fmt.Errorf("acl: node %d: another key was registered during its first key login", node.ID)
					default:
						authKey = presented
						log.Printf("acl: node %d registered its key; it logs in with the key from now on", node.ID)
					}
				}
			default:
				// First issuance, or re-pairing under the identity Core already
				// has: a row with no secret yet, a key row whose key an operator
				// rejected, or a key row the node now presents a DIFFERENT proven
				// key for (that last one only through an admission, see (1)). The
				// same row either way - the node keeps its id, its servers and its
				// Redis users.
				if key != nil && len(presented) == 0 {
					recordRefusal("this node logs in with a key and presented none: its image predates keys, or it could not read its .node_key")
					sendFail("this node logs in with a key and presented none. Run a current image with its .node_key in place " +
						"(the node logs why it could not read it), or reset its pairing in Settings -> Nodes")
					return fmt.Errorf("acl: node %d holds a key row and presented no key", node.ID)
				}
				// First issuance for a known node. Accept EITHER:
				//  (1) a cluster_proof (HMAC under CLUSTER_SECRET) — the operator's
				//      own machines, which hold it and recover by themselves; or
				//  (2) an admission an operator granted in the panel, bound to the
				//      address this connection is actually coming from.
				// EnsureExisting below re-issues the secret + re-provisions the ACL under
				// the SAME token/id (a fresh secret when node_secret_enc was cleared, as
				// every Reset pairing does; the stored one for a key node after Roll key
				// or an approval, which leave it alone).
				// Neither path is gated by admission control: this is a known id, not a
				// new registration.
				//
				// (2) replaced a single-use token an operator had to put in the node's
				// own environment and restart it for. The check is deliberately the
				// same SHAPE - one-shot, consumed here, refusable - and the address
				// binding is what a token in an env var could not offer: the identity
				// on a refused attempt is self-claimed, so "this id" alone would admit
				// whoever knocks with it next.
				//
				// (1) is the operator's door and opens only for the operator's rows.
				// A customer's (BYON) machine never holds CLUSTER_SECRET, so a
				// cluster proof for an owned row is by definition not that machine.
				// Accepted here, it let anyone holding CLUSTER_SECRET and a customer
				// node's id put their own key on that row, be handed the node's
				// stored service secret and its server commands, and shut the real
				// node out. An owned row re-pairs only through an admission armed in
				// the panel.
				//
				// An External node's row is closed the same way, for the same reason:
				// it is unowned, but it enrolled with a platform token and holds no
				// CLUSTER_SECRET, so a cluster proof for it is not that machine either.
				// Legacy unowned rows (cluster_proof or no marker) keep the door.
				//
				// And it never overrides a live login credential. It counts only for
				// a row that holds no key (Reset pairing, Roll key or an approval
				// moved it aside) and, if the row never had one, no secret either -
				// the rule from before keys, when a row holding a secret wanted the
				// HMAC of it and the cluster proof counted only for a row without
				// one. A node's token is close to public (hub:node-link:<token>,
				// beam:node:<token>, GET /api/nodes), so a cluster proof that
				// replaced a LIVE key would make CLUSTER_SECRET alone a login as
				// every keyed platform node, handing out its stored service secret.
				// A platform node that lost its .node_key therefore comes back
				// through an operator: Roll key or Admit moves the key aside and
				// keeps the secret, and the cluster proof then re-pairs it.
				noLiveLogin := key == nil && (rejected != nil || !hasSecret)
				clusterProof := !node.Owned && !node.PlatformToken && noLiveLogin && s.acl.VerifyClusterProof(node.Token, auth.ClusterProof)
				if !clusterProof {
					admitted := false
					if s.joins != nil {
						// Roll key arms before the node has its new key, so that
						// admission can only name an address - and behind the warp
						// leader every tunnelled machine has the same one. The secret
						// survives a Roll, and a node answers the nonce with it beside
						// its signature, so the answer says which of them this is.
						secretProved := !hasSecret
						if hasSecret && cr.GetResponse() != "" {
							ok, verr := s.acl.VerifyChallenge(ctx, node.ID, nonce, cr.GetResponse())
							if verr != nil {
								sendFail("acl state error")
								return fmt.Errorf("acl: checking the secret of node %d: %w", node.ID, verr)
							}
							secretProved = ok
						}
						ok, aerr := s.joins.ConsumeJoinApproval(node.Token, peerIPString(ctx), presentedFingerprint, secretProved)
						if aerr != nil {
							sendFail("admission check failed")
							return fmt.Errorf("acl: node %d admission check failed: %w", node.ID, aerr)
						}
						admitted = ok
					}
					if !admitted {
						reason := "waiting to be admitted: no cluster secret and no approval"
						fail := "this node is not admitted; approve it in Settings -> Nodes"
						switch {
						case node.Owned && auth.ClusterProof != "":
							reason = "a cluster proof was presented for a customer's node, which re-pairs only through an admission"
						case node.PlatformToken && auth.ClusterProof != "":
							reason = "a cluster proof was presented for an External node, which holds no cluster secret and re-pairs only through an admission"
						case key != nil && !node.Owned:
							reason = "the node presents a different key than the live one Core holds for it, and only an operator replaces a live key. " +
								"If it lost its .node_key, use Roll key in Settings -> Nodes or Admit it here: it keeps its secret and its game servers"
							fail = "this node presents a different key than the live one Core holds for it, and only an operator replaces a live key: " +
								"Roll key in Settings -> Nodes, or Admit under Connection attempts"
						case key != nil:
							reason = "the node presents a different key than Core holds for it"
						}
						recordRefusal(reason)
						sendFail(fail)
						return fmt.Errorf("acl: node %d first-issuance without cluster proof or panel admission", node.ID)
					}
				}
				// Stored before any secret is handed out: if it cannot be, the
				// node would be let in on a key Core does not know it holds.
				if len(presented) > 0 {
					stored, serr := storeKey()
					if serr != nil {
						sendFail("acl state error")
						return fmt.Errorf("acl: storing the key of node %d: %w", node.ID, serr)
					}
					if !stored {
						recordRefusal("another Core replica registered a different key for this node during its re-pair")
						sendFail("this node's key changed while it was being admitted; connect again")
						return fmt.Errorf("acl: node %d: another key was registered during its re-pair", node.ID)
					}
					authKey = presented
				}
				// The node is re-admitted, so it gets its secret: a fresh one when
				// the row has none, the one Core already holds when it has one.
				// Minted only in the first case, so re-pairing a key node never
				// rotates what its Redis passwords derive from.
				rehand = true
			}
			secretHex, perr := s.acl.EnsureExisting(ctx, node.ID, node.Token)
			if perr != nil {
				sendFail("acl provision failed")
				return fmt.Errorf("acl: provision failed for node %d: %w", node.ID, perr)
			}
			// Nothing has left Core yet; see stillPaired. After this the secret is
			// sent and the stream registered.
			hmacResp := ""
			if hmacNonce != "" {
				hmacResp = cr.Response
			}
			paired, cerr := stillPaired(node.ID, authKey, hmacNonce, hmacResp)
			if cerr != nil {
				sendFail("acl state error")
				return fmt.Errorf("acl: re-reading the pairing of node %d: %w", node.ID, cerr)
			}
			if !paired {
				recordRefusal("the node's pairing changed while it logged in (Reset pairing, Roll key or an approval)")
				sendFail("the node's pairing changed during login; connect again")
				return fmt.Errorf("acl: node %d: its pairing changed during the login; nothing handed out, not registered", node.ID)
			}
			provedKey, provedNonce, provedResp = authKey, hmacNonce, hmacResp
			res := &pb.AuthResult{Ok: true, CoreId: s.coreID, AclEnabled: true, RedisAddr: s.redisAddrFor(node.Owned),
				ModpackMirrorHost: s.modpackMirrorHost()}
			applyUpdateWarning(res, verdict)
			if !hasSecret || rehand {
				// A first issue for this known node (the secret was reset), or the
				// existing secret handed back to a node that proved its key or was
				// re-admitted. EnsureExisting mints only when the row holds none,
				// so in the second case this is the stored value, byte for byte.
				res.NodeSecret = secretHex
			}
			if err := stream.Send(&pb.NodeMessage{Payload: &pb.NodeMessage_AuthResult{AuthResult: res}}); err != nil {
				return fmt.Errorf("failed to send auth result: %w", err)
			}
			// It is in. The list is of machines needing attention, not a history,
			// so the row goes rather than lingering as a resolved-looking warning.
			if s.joins != nil {
				if err := s.joins.ForgetJoinAttempts(node.Token); err != nil {
					log.Printf("acl: could not clear the refused-join record for node %d: %v", node.ID, err)
				}
			}
		}
	}

	// Every branch above either returned or authenticated the node, so this one
	// line covers the challenge, the first issuance and a new enrolment alike.
	// Best-effort: it feeds the roll-key action, and a node that has just proved
	// itself must not be turned away because a bookkeeping write failed.
	if s.joins != nil {
		if err := s.joins.RecordAuthenticated(node.ID, peerIPString(ctx)); err != nil {
			log.Printf("acl: could not record the authenticated address for node %d: %v", node.ID, err)
		}
	}

	// Step 4: Register connection
	conn := s.registry.RegisterProved(node.ID, node.Token, stream, provedKey)
	log.Printf("gRPC: Node %d connected (token=%s...)", node.ID, tokenPrefix(node.Token))

	defer func() {
		// Pass this stream's own connection: by the time a dead stream gets here
		// the node may already have reconnected and taken over the map entry, and
		// tearing that one down would leave a connected node unreachable.
		s.registry.Unregister(node.ID, conn)
		log.Printf("gRPC: Node %d disconnected", node.ID)
	}()

	// Step 5: Read loop — route incoming messages to waiting handlers. It runs
	// beside this handler so the handler can end the stream: returning is the
	// only way a server ends a gRPC stream, and Recv returns once it has.
	readDone := make(chan error, 1)
	go func() { readDone <- s.readNodeStream(ctx, stream, node, conn) }()
	recheck := time.NewTicker(pairingRecheck)
	defer recheck.Stop()
	for {
		select {
		case err := <-readDone:
			return err
		case <-recheck.C:
			// A deleted node goes first: it is the strongest revocation there is,
			// and the only one a login without a key or a secret answer reveals.
			if _, err := s.nodeLookup.GetNodeByToken(node.Token); errors.Is(err, ErrNodeNotFound) {
				log.Printf("gRPC: node %d was deleted; closing its stream", node.ID)
				return fmt.Errorf("node %d: deleted while connected", node.ID)
			}
			paired, err := stillPaired(node.ID, provedKey, provedNonce, provedResp)
			if err != nil {
				// A database blip is not a revocation; ask again next tick.
				continue
			}
			if !paired {
				log.Printf("gRPC: node %d: its pairing was revoked (Reset pairing or Roll key); closing its stream", node.ID)
				return fmt.Errorf("node %d: pairing revoked while connected", node.ID)
			}
		}
	}
}

func (s *Server) readNodeStream(ctx context.Context, stream pb.NodeService_NodeConnectServer, node *Node, conn *NodeConnection) error {
	nodeRequestSlots := make(chan struct{}, maxConcurrentNodeRequests)
	for {
		msg, err := stream.Recv()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("node %d stream error: %w", node.ID, err)
		}

		// A request the node started. Decided by the flag and nothing else, so it
		// can never be mistaken for a reply to one of Core's own requests, and
		// answered off this loop. The identity handed on is the one this stream
		// authenticated above.
		if msg.NodeRequest {
			s.registry.serveNodeRequest(ctx, *node, conn, nodeRequestSlots, msg)
			continue
		}

		// Route response to the handler waiting on this request_id
		if !conn.RouteResponse(msg) {
			log.Printf("gRPC: Node %d sent unroutable message (request_id=%s)", node.ID, msg.RequestId)
		}

		// Close the streaming channel when the final TransferDone arrives.
		if IsFinalTransferDone(msg) {
			conn.CloseStreamingRequest(msg.RequestId)
		}
	}
}

// StartGRPCServer binds the port, starts serving in its own goroutine and
// returns the server so the caller can shut it down. When tlsEnabled is set, it
// presents the cluster-wide certificate derived from clusterSecret
// (CLUSTER_SECRET) so nodes can pin its fingerprint; otherwise it serves
// plaintext (unchanged behavior).
//
// Returning the *grpc.Server is the point of this signature: the server used to
// be a local here, so nothing outside could call GracefulStop and every node
// stream was severed by process exit instead of drained. Bind errors are
// returned synchronously rather than raised from inside a goroutine, so a port
// clash now fails the caller's boot sequence at a defined point.
func StartGRPCServer(port int, registry *Registry, lookup NodeLookup, coreID string, acl ACLHandshake, admission AdmissionChecker, joins JoinAttemptRecorder, tlsEnabled bool, clusterSecret, redisAddr string, publicURL func() string) (*grpc.Server, error) {
	lis, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
	if err != nil {
		return nil, fmt.Errorf("failed to listen on port %d: %w", port, err)
	}

	opts := []grpc.ServerOption{
		// Detect a SILENTLY dead node - a frozen VM or a network blackhole that
		// never sends a TCP RST - within ~15s rather than ~40s. Time is how long
		// an idle connection sits before Core pings it; Timeout is how long it
		// then waits for the ack. A streaming request (file download/upload, the
		// tab-proxy bridge) blocks in `range ch` until this fires, so the sum is
		// how long a user waits on a vanished node before seeing an error.
		//
		// Only Time was lowered. Timeout stays at 10s on purpose: it bounds the
		// ack wait, and a node saturating its uplink with a large transfer can
		// legitimately delay a ping ack by a few seconds, so a tight Timeout
		// would kill the very upload in progress. Lowering Time (how OFTEN we
		// check) is the risk-free half; the ping is a tiny frame.
		grpc.KeepaliveParams(keepalive.ServerParameters{
			Time:    5 * time.Second,
			Timeout: 10 * time.Second,
		}),
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{
			MinTime:             10 * time.Second,
			PermitWithoutStream: true,
		}),
		grpc.MaxRecvMsgSize(128 * 1024), // 128KB max message (64KB chunks + overhead)
	}

	if tlsEnabled {
		cert, fp, cerr := beamauth.DeriveClusterGRPCCert(clusterSecret)
		if cerr != nil {
			return nil, fmt.Errorf("derive cluster gRPC cert: %w", cerr)
		}
		opts = append(opts, grpc.Creds(credentials.NewServerTLSFromCert(&cert)))
		log.Printf("gRPC: NodeService TLS enabled (fingerprint pinning), cert fp=%s...", fp[:16])
	}

	grpcServer := grpc.NewServer(opts...)

	srv := NewServer(registry, lookup, coreID, acl, admission, joins)
	// The mandatory-update policy is installed for the REAL server only. Tests
	// construct Server directly and stay silent about updates unless they ask.
	srv.SetUpdateGate(NewUpdateGate())
	srv.SetRedisAddr(redisAddr)
	srv.SetPublicURLFunc(publicURL)
	pb.RegisterNodeServiceServer(grpcServer, srv)

	log.Printf("gRPC: NodeService listening on :%d", port)
	go func() {
		// Serve returns nil after Stop/GracefulStop, so an orderly shutdown is
		// silent here and only a genuine serve failure is logged. It is logged
		// rather than fatal: by the time this can fail the caller owns the
		// process lifecycle and may already be shutting down.
		if err := grpcServer.Serve(lis); err != nil {
			log.Printf("gRPC: NodeService stopped serving: %v", err)
		}
	}()
	return grpcServer, nil
}
