package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"

	"github.com/kryptokrates/nektar-core/chain"
	"github.com/kryptokrates/nektar-core/core"
	"github.com/kryptokrates/nektar-core/lattice"
	"github.com/kryptokrates/nektar-core/store"
)

type sqliteLatticeStore struct {
	db *store.DB
}

func (l *sqliteLatticeStore) LoadLatticeStates() ([]lattice.ShardState, error) {
	rows, err := l.db.LoadLatticeStates()
	if err != nil {
		return nil, err
	}
	out := make([]lattice.ShardState, len(rows))
	for i, r := range rows {
		edges := make([]lattice.DomainEdge, len(r.DomainEdges))
		for j, e := range r.DomainEdges {
			edges[j] = lattice.DomainEdge{Parent: e.Parent, Child: e.Child}
		}
		out[i] = lattice.ShardState{
			Shard:              r.Shard,
			Epoch:              r.Epoch,
			CounterpartyPubHex: r.CounterpartyPubHex,
			DomainEdges:        edges,
		}
	}
	return out, nil
}

func (l *sqliteLatticeStore) SaveLatticeState(st lattice.ShardState) error {
	edges := make([]store.LatticeDomainEdge, len(st.DomainEdges))
	for i, e := range st.DomainEdges {
		edges[i] = store.LatticeDomainEdge{Parent: e.Parent, Child: e.Child}
	}
	return l.db.SaveLatticeState(store.LatticeShardState{
		Shard:              st.Shard,
		Epoch:              st.Epoch,
		CounterpartyPubHex: st.CounterpartyPubHex,
		DomainEdges:        edges,
	})
}

// custodyBackend implements signer.Backend backed by real chain.Port wallet custody,
// persistent SQLite lattice state (signer-state.sqlite), and lattice.Manager.
type custodyBackend struct {
	port *chain.Port
	db   *store.DB
	lat  *lattice.Manager
}

func openCustodyBackend(ctx context.Context, network, dir string) (*custodyBackend, error) {
	dbPath := ":memory:"
	if network != "memory" {
		dbPath = filepath.Join(dir, "signer-state.sqlite")
	}
	db, err := store.Open(dbPath)
	if err != nil {
		return nil, fmt.Errorf("open signer state db: %w", err)
	}
	port, err := chain.Open(ctx, chain.Config{
		Network:    network,
		DataDir:    dir,
		WalletMode: "embedded",
	})
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("open chain custody: %w", err)
	}
	lat := lattice.NewManager(port.DeriveLatticeRoot)
	lat.AttachTwoPartyECDH(port.DeriveLatticeRootWithCounterparty, port.DefaultLatticeCounterpartyPub)
	if err := lat.SetPersistence(&sqliteLatticeStore{db: db}); err != nil {
		_ = port.Close()
		_ = db.Close()
		return nil, fmt.Errorf("load lattice state: %w", err)
	}
	return &custodyBackend{port: port, db: db, lat: lat}, nil
}

func (b *custodyBackend) Close() error {
	if b.port != nil {
		_ = b.port.Close()
	}
	if b.db != nil {
		return b.db.Close()
	}
	return nil
}

func (b *custodyBackend) IdentityPubHex() string {
	return b.port.IdentityPubHex()
}

func (b *custodyBackend) SigningPubKeyHex(ctx context.Context) (string, error) {
	pub, err := b.port.SigningPubKey(ctx)
	if err != nil || pub == nil {
		return b.port.IdentityPubHex(), err
	}
	return hex.EncodeToString(pub.Compressed()), nil
}

func (b *custodyBackend) SignDigest(ctx context.Context, digest32 []byte) (string, string, error) {
	sig, err := b.port.SignDigest(ctx, digest32)
	if err != nil {
		return "", b.IdentityPubHex(), err
	}
	pub, _ := b.SigningPubKeyHex(ctx)
	return hex.EncodeToString(sig), pub, nil
}

func (b *custodyBackend) MintKeyRing(ctx context.Context, req lattice.KeyRingRequest, allowLockedVault bool) (*lattice.KeyRing, error) {
	// Defense in depth: never permit tier >= 80 unless Broker explicitly verified cold-operator approval.
	req.AllowOwnerVaultInternal = allowLockedVault
	return b.lat.IssueKeyRing(ctx, req, func(d []byte) (string, string, error) {
		return b.SignDigest(ctx, d)
	})
}

func (b *custodyBackend) SealFragment(ctx context.Context, in lattice.GGMSealInput) (*lattice.SealedEnvelope, error) {
	env, ck, err := b.lat.SealFragmentGGM(ctx, in)
	core.Zero32Array(&ck)
	return env, err
}

func (b *custodyBackend) ComputeTierHMAC(ctx context.Context, shard string, epoch uint64, level int, plaintext []byte) (string, error) {
	return b.lat.ComputeTierContentHMAC(ctx, shard, epoch, level, plaintext)
}

func (b *custodyBackend) BuildManifest(ctx context.Context, shard string, epoch uint64) (*lattice.Manifest, error) {
	return b.lat.BuildManifestGGM(ctx, shard, epoch)
}

func (b *custodyBackend) UnlockLockedVaultItem(ctx context.Context, shard string, seq int64) ([]byte, error) {
	rec, err := b.db.GetFragment(shard, seq)
	if err != nil {
		return nil, fmt.Errorf("fragment %s#%d not in signer custody store: %w", shard, seq, err)
	}
	var env lattice.SealedEnvelope
	if err := json.Unmarshal(rec.KeyedMeta, &env); err != nil {
		return nil, fmt.Errorf("invalid sealed envelope metadata for %s#%d: %w", shard, seq, err)
	}
	return b.lat.OpenFragmentGGMForOwner(ctx, &env)
}
