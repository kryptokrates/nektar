// NektarAnchorV5 — versioned v5 Rúnar Merkle Automaton covenant adding the <= 256-byte
// compiled DFA transition matrix check (US12530205B2) via OP_SPLIT + OP_DROP (< 15 Script opcodes)
// while keeping historical NektarAnchor v4 (NektarAnchor.runar.go / NektarAnchor.json) frozen intact.
package contracts

import runar "github.com/icellan/runar/packages/runar-go"

type NektarAnchorV5 struct {
	runar.StatefulSmartContract
	MetaFlag     runar.ByteString
	GenesisOwner runar.PubKey
	N            runar.Bigint
	Size         runar.Bigint
	R            runar.Sha256Digest
	Rp           runar.Sha256Digest
	StateHash    runar.Sha256Digest
	MmrRoot      runar.Sha256Digest
	DfaTable     runar.ByteString // <= 256B compiled transition matrix Table[q*numSymbols + sigma]
	NumSymbols   runar.Bigint     // |Sigma| <= 16
	Phase        runar.Bigint     // current finite control state q in Q (5=halted, 6=forgotten absorbing 0xFF sinks)
	TagRprime    runar.ByteString
	OwnerPkh     runar.ByteString
}

func (c *NektarAnchorV5) Append(
	sig runar.Sig,
	pubKey runar.PubKey,
	symbol runar.Bigint,
	newR runar.Sha256Digest,
	newSize runar.Bigint,
	batchMetaHash runar.Sha256Digest,
	newMmrRoot runar.Sha256Digest,
) {
	runar.Assert(runar.Hash160(pubKey) == c.OwnerPkh)
	runar.Assert(runar.CheckSig(sig, pubKey))
	runar.Assert(symbol >= 0 && symbol < c.NumSymbols)

	// < 15-opcode OP_SPLIT + OP_DROP table lookup: nextPhase = DfaTable[Phase*NumSymbols + symbol] != 0xFF.
	offset := c.Phase*c.NumSymbols + symbol
	cell := runar.Substr(c.DfaTable, offset, 1)
	runar.Assert(cell != "\xff")
	nextPhase := runar.Bin2Num(runar.Cat(cell, "\x00"))

	newRp := runar.Hash256(runar.Cat(c.TagRprime, runar.Cat(c.Rp, runar.Cat(newR, runar.Num2Bin(newSize, 8)))))
	newState := runar.Hash256(runar.Cat(c.StateHash, runar.Cat(newR, runar.Cat(batchMetaHash, newMmrRoot))))
	c.AddOutput(1, c.MetaFlag, c.GenesisOwner, c.N+1, newSize, newR, newRp, newState, newMmrRoot, c.DfaTable, c.NumSymbols, nextPhase, c.TagRprime, c.OwnerPkh)
}
