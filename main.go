package main

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"math"
	"math/bits"
	"math/rand"
	"os"
	"strconv"
	"strings"
	"time"
)

// ============================================================================
// 1. КОНСТАНТЫ И ТИПЫ ДОСКИ
// ============================================================================

const (
	White = 0
	Black = 1

	Pawn   = 0
	Knight = 1
	Bishop = 2
	Rook   = 3
	Queen  = 4
	King   = 5
	None   = 6

	FlagQuiet       uint16 = 0
	FlagDoublePawn  uint16 = 1
	FlagKingCastle  uint16 = 2
	FlagQueenCastle uint16 = 3
	FlagCapture     uint16 = 4
	FlagEP          uint16 = 5
	FlagPromoN      uint16 = 8
	FlagPromoB      uint16 = 9
	FlagPromoR      uint16 = 10
	FlagPromoQ      uint16 = 11

	CastleWK uint8 = 1
	CastleWQ uint8 = 2
	CastleBK uint8 = 4
	CastleBQ uint8 = 8

	FileA uint64 = 0x0101010101010101
	FileB uint64 = FileA << 1
	FileG uint64 = FileA << 6
	FileH uint64 = FileA << 7

	Rank1 uint64 = 0x00000000000000FF
	Rank2 uint64 = Rank1 << 8
	Rank7 uint64 = Rank1 << 48
	Rank8 uint64 = Rank1 << 56
)

type Move uint16

const NullMove Move = 0

func NewMove(from, to int, flags uint16) Move {
	return Move((flags&0xF)<<12 | uint16(to&0x3F)<<6 | uint16(from&0x3F))
}

func (m Move) From() int         { return int(m & 0x3F) }
func (m Move) To() int           { return int((m >> 6) & 0x3F) }
func (m Move) Flags() uint16     { return uint16(m>>12) & 0xF }
func (m Move) IsCapture() bool   { return (m.Flags() & 4) != 0 }
func (m Move) IsPromotion() bool { return (m.Flags() & 8) != 0 }
func (m Move) IsEP() bool        { return m.Flags() == FlagEP }
func (m Move) PromoPiece() int   { return int(m.Flags()&3) + Knight }

func (m Move) String() string {
	if m == NullMove {
		return "0000"
	}
	f, t := m.From(), m.To()
	res := fmt.Sprintf("%c%c%c%c", 'a'+f%8, '1'+f/8, 'a'+t%8, '1'+t/8)
	if m.IsPromotion() {
		promos := "nbrq"
		res += string(promos[m.Flags()&3])
	}
	return res
}

type UndoState struct {
	Captured int
	Castle   uint8
	EP       int
	HalfMove int
	Hash     uint64
}

type Position struct {
	Pieces   [6]uint64
	Colors   [2]uint64
	Mailbox  [64]int
	Side     int
	Castle   uint8
	EP       int
	HalfMove int
	Hash     uint64
	History  [512]UndoState
	HistPly  int
	Acc      AccumulatorStack
}

var (
	zobristPieces [12][64]uint64
	zobristCastle [16]uint64
	zobristEP     [64]uint64
	zobristSide   uint64

	pawnAttacks   [2][64]uint64
	knightAttacks [64]uint64
	kingAttacks   [64]uint64
	lmrTable      [64][64]int

	evalFilePath = "noksiy.nnue"
	bookFilePath = "book.bin"
	useBook      = true
)

var castleMask = [64]uint8{
	0xFF ^ CastleWQ, 0xFF, 0xFF, 0xFF, 0xFF ^ (CastleWK | CastleWQ), 0xFF, 0xFF, 0xFF ^ CastleWK,
	0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF,
	0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF,
	0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF,
	0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF,
	0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF,
	0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF,
	0xFF ^ CastleBQ, 0xFF, 0xFF, 0xFF, 0xFF ^ (CastleBK | CastleBQ), 0xFF, 0xFF, 0xFF ^ CastleBK,
}

func initAll() {
	seed := uint64(0x98F107)
	next := func() uint64 {
		seed ^= seed << 13
		seed ^= seed >> 7
		seed ^= seed << 17
		return seed
	}
	for p := 0; p < 12; p++ {
		for sq := 0; sq < 64; sq++ {
			zobristPieces[p][sq] = next()
		}
	}
	for i := 0; i < 16; i++ {
		zobristCastle[i] = next()
	}
	for sq := 0; sq < 64; sq++ {
		zobristEP[sq] = next()
	}
	zobristSide = next()

	for sq := 0; sq < 64; sq++ {
		b := uint64(1) << sq
		pawnAttacks[White][sq] = ((b << 7) &^ FileH) | ((b << 9) &^ FileA)
		pawnAttacks[Black][sq] = ((b >> 9) &^ FileH) | ((b >> 7) &^ FileA)

		knightAttacks[sq] = ((b << 17) &^ FileA) | ((b << 15) &^ FileH) |
			((b << 10) &^ (FileA | FileB)) | ((b << 6) &^ (FileG | FileH)) |
			((b >> 15) &^ FileA) | ((b >> 17) &^ FileH) |
			((b >> 6) &^ (FileA | FileB)) | ((b >> 10) &^ (FileG | FileH))

		kingAttacks[sq] = ((b << 1) &^ FileA) | ((b >> 1) &^ FileH) | (b << 8) | (b >> 8) |
			((b << 9) &^ FileA) | ((b << 7) &^ FileH) |
			((b >> 7) &^ FileA) | ((b >> 9) &^ FileH)
	}

	for d := 1; d < 64; d++ {
		for m := 1; m < 64; m++ {
			lmrTable[d][m] = int(0.75 + math.Log(float64(d))*math.Log(float64(m))/2.25)
		}
	}

	_ = LoadNNUE(evalFilePath)
	_ = LoadPolyglotBook(bookFilePath)
	LoadLearnedPuzzles()
}

// ============================================================================
// 2. ПОЗИЦИЯ, FEN И ХОДЫ (С ИНКРЕМЕНТАЛЬНЫМ NNUE)
// ============================================================================

func NewStartPos() Position {
	return ParseFEN("rnbqkbnr/pppppppp/8/8/8/8/PPPPPPPP/RNBQKBNR w KQkq - 0 1")
}

func ParseFEN(fen string) Position {
	var pos Position
	for i := 0; i < 64; i++ {
		pos.Mailbox[i] = 12
	}
	pos.EP = -1

	parts := strings.Fields(fen)
	if len(parts) < 4 {
		return pos
	}

	rank, file := 7, 0
	for _, ch := range parts[0] {
		if ch == '/' {
			rank--
			file = 0
		} else if ch >= '1' && ch <= '8' {
			file += int(ch - '0')
		} else {
			sq := rank*8 + file
			idx := strings.IndexByte("PNBRQKpnbrqk", byte(ch))
			if idx != -1 {
				pos.putPieceRaw(idx/6, idx%6, sq)
			}
			file++
		}
	}

	if parts[1] == "b" {
		pos.Side = Black
	}

	for _, ch := range parts[2] {
		switch ch {
		case 'K':
			pos.Castle |= CastleWK
		case 'Q':
			pos.Castle |= CastleWQ
		case 'k':
			pos.Castle |= CastleBK
		case 'q':
			pos.Castle |= CastleBQ
		}
	}

	if parts[3] != "-" && len(parts[3]) == 2 {
		f := int(parts[3][0] - 'a')
		r := int(parts[3][1] - '1')
		if f >= 0 && f < 8 && r >= 0 && r < 8 {
			pos.EP = r*8 + f
		}
	}

	var h uint64
	for sq := 0; sq < 64; sq++ {
		if code := pos.Mailbox[sq]; code != 12 {
			h ^= zobristPieces[code][sq]
		}
	}
	h ^= zobristCastle[pos.Castle]
	if pos.EP != -1 {
		h ^= zobristEP[pos.EP]
	}
	if pos.Side == Black {
		h ^= zobristSide
	}
	pos.Hash = h
	pos.Acc.Ply = 0
	pos.Acc.Stack[0].Computed = false
	return pos
}

func (pos *Position) PiecesBB(color, piece int) uint64 { return pos.Colors[color] & pos.Pieces[piece] }
func (pos *Position) Occupied() uint64               { return pos.Colors[0] | pos.Colors[1] }
func (pos *Position) KingSq(color int) int           { return bits.TrailingZeros64(pos.PiecesBB(color, King)) }

func (pos *Position) putPieceRaw(color, piece, sq int) {
	bit := uint64(1) << sq
	pos.Colors[color] |= bit
	pos.Pieces[piece] |= bit
	code := color*6 + piece
	pos.Mailbox[sq] = code
	pos.Hash ^= zobristPieces[code][sq]
}

func (pos *Position) putPieceAcc(color, piece, sq int) {
	pos.putPieceRaw(color, piece, sq)
	fw, fb := featureIndices(color*6+piece, sq)
	pos.Acc.Dirty[pos.Acc.Ply].PushAdd(fw, fb)
}

func (pos *Position) removePieceAcc(color, piece, sq int) {
	bit := uint64(1) << sq
	pos.Colors[color] ^= bit
	pos.Pieces[piece] ^= bit
	code := color*6 + piece
	pos.Mailbox[sq] = 12
	pos.Hash ^= zobristPieces[code][sq]
	fw, fb := featureIndices(code, sq)
	pos.Acc.Dirty[pos.Acc.Ply].PushSub(fw, fb)
}

func (pos *Position) removePieceNoAcc(color, piece, sq int) {
	bit := uint64(1) << sq
	pos.Colors[color] ^= bit
	pos.Pieces[piece] ^= bit
	pos.Mailbox[sq] = 12
}

func (pos *Position) MakeMove(m Move) {
	us := pos.Side
	them := us ^ 1
	from, to := m.From(), m.To()
	flags := m.Flags()
	piece := pos.Mailbox[from] % 6

	captured := None
	if m.IsEP() {
		captured = Pawn
	} else if m.IsCapture() {
		captured = pos.Mailbox[to] % 6
	}

	pos.History[pos.HistPly] = UndoState{
		Captured: captured,
		Castle:   pos.Castle,
		EP:       pos.EP,
		HalfMove: pos.HalfMove,
		Hash:     pos.Hash,
	}
	pos.HistPly++

	pos.Acc.Ply++
	pos.Acc.Stack[pos.Acc.Ply].Computed = false
	pos.Acc.Dirty[pos.Acc.Ply].Clear()

	if pos.EP != -1 {
		pos.Hash ^= zobristEP[pos.EP]
		pos.EP = -1
	}

	if piece == Pawn || m.IsCapture() {
		pos.HalfMove = 0
	} else {
		pos.HalfMove++
	}

	if m.IsEP() {
		capSq := to - 8
		if us == Black {
			capSq = to + 8
		}
		pos.removePieceAcc(them, Pawn, capSq)
	} else if captured != None {
		pos.removePieceAcc(them, captured, to)
	}

	pos.removePieceAcc(us, piece, from)
	if m.IsPromotion() {
		pos.putPieceAcc(us, m.PromoPiece(), to)
	} else {
		pos.putPieceAcc(us, piece, to)
	}

	if flags == FlagKingCastle {
		if us == White {
			pos.removePieceAcc(White, Rook, 7)
			pos.putPieceAcc(White, Rook, 5)
		} else {
			pos.removePieceAcc(Black, Rook, 63)
			pos.putPieceAcc(Black, Rook, 61)
		}
	} else if flags == FlagQueenCastle {
		if us == White {
			pos.removePieceAcc(White, Rook, 0)
			pos.putPieceAcc(White, Rook, 3)
		} else {
			pos.removePieceAcc(Black, Rook, 56)
			pos.putPieceAcc(Black, Rook, 59)
		}
	}

	if flags == FlagDoublePawn {
		if us == White {
			pos.EP = from + 8
		} else {
			pos.EP = from - 8
		}
		pos.Hash ^= zobristEP[pos.EP]
	}

	pos.Hash ^= zobristCastle[pos.Castle]
	pos.Castle &= castleMask[from] & castleMask[to]
	pos.Hash ^= zobristCastle[pos.Castle]

	pos.Side = them
	pos.Hash ^= zobristSide
}

func (pos *Position) UnmakeMove(m Move) {
	pos.HistPly--
	undo := pos.History[pos.HistPly]

	them := pos.Side
	us := them ^ 1
	from, to := m.From(), m.To()
	flags := m.Flags()

	pos.Side = us
	pos.Castle = undo.Castle
	pos.EP = undo.EP
	pos.HalfMove = undo.HalfMove

	if flags == FlagKingCastle {
		if us == White {
			pos.removePieceNoAcc(White, Rook, 5)
			pos.putPieceRaw(White, Rook, 7)
		} else {
			pos.removePieceNoAcc(Black, Rook, 61)
			pos.putPieceRaw(Black, Rook, 63)
		}
	} else if flags == FlagQueenCastle {
		if us == White {
			pos.removePieceNoAcc(White, Rook, 3)
			pos.putPieceRaw(White, Rook, 0)
		} else {
			pos.removePieceNoAcc(Black, Rook, 59)
			pos.putPieceRaw(Black, Rook, 56)
		}
	}

	if m.IsPromotion() {
		pos.removePieceNoAcc(us, m.PromoPiece(), to)
		pos.putPieceRaw(us, Pawn, from)
	} else {
		piece := pos.Mailbox[to] % 6
		pos.removePieceNoAcc(us, piece, to)
		pos.putPieceRaw(us, piece, from)
	}

	if m.IsEP() {
		capSq := to - 8
		if us == White {
			capSq = to + 8
		}
		pos.putPieceRaw(them, Pawn, capSq)
	} else if undo.Captured != None {
pos.putPieceRaw(them, undo.Captured, to)
}
pos.Hash = undo.Hash
pos.Acc.Ply--
}
func (pos *Position) MakeNullMove() {
pos.History[pos.HistPly] = UndoState{
Captured: None,
Castle:   pos.Castle,
EP:       pos.EP,
HalfMove: pos.HalfMove,
Hash:     pos.Hash,
}
pos.HistPly++
pos.Acc.Ply++
pos.Acc.Stack[pos.Acc.Ply].Computed = false
pos.Acc.Dirty[pos.Acc.Ply].Clear()
if pos.EP != -1 {
pos.Hash ^= zobristEP[pos.EP]
pos.EP = -1
}
pos.HalfMove++
pos.Side ^= 1
pos.Hash ^= zobristSide
}
func (pos *Position) UnmakeNullMove() {
pos.HistPly--
undo := pos.History[pos.HistPly]
pos.Side ^= 1
pos.Castle = undo.Castle
pos.EP = undo.EP
pos.HalfMove = undo.HalfMove
pos.Hash = undo.Hash
pos.Acc.Ply--
}
func (pos *Position) IsRepetition() bool {
start := pos.HistPly - pos.HalfMove
if start < 0 {
start = 0
}
for i := pos.HistPly - 2; i >= start; i -= 2 {
if pos.History[i].Hash == pos.Hash {
return true
}
}
return false
}
func (pos *Position) HasNonPawnMaterial(side int) bool {
return (pos.PiecesBB(side, Knight) | pos.PiecesBB(side, Bishop) | pos.PiecesBB(side, Rook) | pos.PiecesBB(side, Queen)) != 0
}
// ============================================================================
// 3. ДЕБЮТНАЯ КНИГА POLYGLOT И ПАМЯТЬ ЗАДАЧ
// ============================================================================
type PolyglotEntry struct {
Key    uint64
Move   uint16
Weight uint16
Learn  uint32
}
var polyglotBook []PolyglotEntry
func LoadPolyglotBook(path string) error {
f, err := os.Open(path)
if err != nil {
return err
}
defer f.Close()
info, err := f.Stat()
if err != nil {
return err
}
count := info.Size() / 16
entries := make([]PolyglotEntry, count)
for i := int64(0); i < count; i++ {
var buf [16]byte
if _, err := f.Read(buf[:]); err != nil {
break
}
entries[i] = PolyglotEntry{
Key:    binary.BigEndian.Uint64(buf[0:8]),
Move:   binary.BigEndian.Uint16(buf[8:10]),
Weight: binary.BigEndian.Uint16(buf[10:12]),
Learn:  binary.BigEndian.Uint32(buf[12:16]),
}
}
polyglotBook = append(polyglotBook, entries...)
return nil
}
func (pos *Position) ProbeBook() Move {
if !useBook || len(polyglotBook) == 0 {
return NullMove
}
var candidates []PolyglotEntry
totalWeight := 0
for _, e := range polyglotBook {
if e.Key == pos.Hash && e.Weight > 0 {
candidates = append(candidates, e)
totalWeight += int(e.Weight)
}
}
if totalWeight == 0 {
return NullMove
}
r := rand.Intn(totalWeight)
acc := 0
for _, c := range candidates {
acc += int(c.Weight)
if r < acc {
from := int((c.Move >> 6) & 0x3F)
to := int(c.Move & 0x3F)
promo := int((c.Move >> 12) & 0x7)
uci := fmt.Sprintf("%c%c%c%c", 'a'+from%8, '1'+from/8, 'a'+to%8, '1'+to/8)
if promo > 0 && promo <= 4 {
uci += string("nbrq"[promo-1])
}
return pos.ParseUCIMove(uci)
}
}
return NullMove
}
// ============================================================================
// 4. ГЕНЕРАТОР ХОДОВ И PERFT
// ============================================================================
func bishopAttacks(sq int, occ uint64) uint64 {
var attacks uint64
r0, f0 := sq/8, sq%8
for r, f := r0+1, f0+1; r < 8 && f < 8; r, f = r+1, f+1 {
bit := uint64(1) << (r8 + f)
attacks |= bit
if (occ & bit) != 0 {
break
}
}
for r, f := r0+1, f0-1; r < 8 && f >= 0; r, f = r+1, f-1 {
bit := uint64(1) << (r8 + f)
attacks |= bit
if (occ & bit) != 0 {
break
}
}
for r, f := r0-1, f0+1; r >= 0 && f < 8; r, f = r-1, f+1 {
bit := uint64(1) << (r8 + f)
attacks |= bit
if (occ & bit) != 0 {
break
}
}
for r, f := r0-1, f0-1; r >= 0 && f >= 0; r, f = r-1, f-1 {
bit := uint64(1) << (r8 + f)
attacks |= bit
if (occ & bit) != 0 {
break
}
}
return attacks
}
func rookAttacks(sq int, occ uint64) uint64 {
var attacks uint64
r0, f0 := sq/8, sq%8
for r := r0 + 1; r < 8; r++ {
bit := uint64(1) << (r8 + f0)
attacks |= bit
if (occ & bit) != 0 {
break
}
}
for r := r0 - 1; r >= 0; r-- {
bit := uint64(1) << (r8 + f0)
attacks |= bit
if (occ & bit) != 0 {
break
}
}
for f := f0 + 1; f < 8; f++ {
bit := uint64(1) << (r08 + f)
attacks |= bit
if (occ & bit) != 0 {
break
}
}
for f := f0 - 1; f >= 0; f-- {
bit := uint64(1) << (r08 + f)
attacks |= bit
if (occ & bit) != 0 {
break
}
}
return attacks
}
func (pos *Position) IsSquareAttacked(sq int, bySide int) bool {
if (pawnAttacks[bySide^1][sq] & pos.PiecesBB(bySide, Pawn)) != 0 {
return true
}
if (knightAttacks[sq] & pos.PiecesBB(bySide, Knight)) != 0 {
return true
}
if (kingAttacks[sq] & pos.PiecesBB(bySide, King)) != 0 {
return true
}
occ := pos.Occupied()
if (bishopAttacks(sq, occ) & (pos.PiecesBB(bySide, Bishop) | pos.PiecesBB(bySide, Queen))) != 0 {
return true
}
if (rookAttacks(sq, occ) & (pos.PiecesBB(bySide, Rook) | pos.PiecesBB(bySide, Queen))) != 0 {
return true
}
return false
}
func (pos *Position) InCheck(side int) bool {
return pos.IsSquareAttacked(pos.KingSq(side), side^1)
}
func (pos *Position) GenerateMoves(moves *[256]Move) int {
return pos.genMovesInternal(moves, false)
}
func (pos *Position) GenerateCaptures(moves *[256]Move) int {
return pos.genMovesInternal(moves, true)
}
func (pos *Position) genMovesInternal(moves *[256]Move, capturesOnly bool) int {
count := 0
us := pos.Side
them := us ^ 1
occ := pos.Occupied()
empty := ^occ
enemies := pos.Colors[them]
addMove := func(m Move) {
moves[count] = m
count++
}
addPromos := func(from, to int, isCap bool) {
capBit := uint16(0)
if isCap {
capBit = FlagCapture
}
addMove(NewMove(from, to, FlagPromoQ|capBit))
if !capturesOnly {
addMove(NewMove(from, to, FlagPromoR|capBit))
addMove(NewMove(from, to, FlagPromoB|capBit))
addMove(NewMove(from, to, FlagPromoN|capBit))
}
}
pawns := pos.PiecesBB(us, Pawn)
if us == White {
if !capturesOnly {
single := (pawns << 8) & empty
double := ((single & (Rank2 << 8)) << 8) & empty
for bb := single; bb != 0; bb &= bb - 1 {
to := bits.TrailingZeros64(bb)
if to >= 56 {
addPromos(to-8, to, false)
} else {
addMove(NewMove(to-8, to, FlagQuiet))
}
}
for bb := double; bb != 0; bb &= bb - 1 {
to := bits.TrailingZeros64(bb)
addMove(NewMove(to-16, to, FlagDoublePawn))
}
}
for capL := ((pawns << 7) &^ FileH) & enemies; capL != 0; capL &= capL - 1 {
to := bits.TrailingZeros64(capL)
if to >= 56 {
addPromos(to-7, to, true)
} else {
addMove(NewMove(to-7, to, FlagCapture))
}
}
for capR := ((pawns << 9) &^ FileA) & enemies; capR != 0; capR &= capR - 1 {
to := bits.TrailingZeros64(capR)
if to >= 56 {
addPromos(to-9, to, true)
} else {
addMove(NewMove(to-9, to, FlagCapture))
}
}
if pos.EP != -1 {
for epAtt := pawnAttacks[Black][pos.EP] & pawns; epAtt != 0; epAtt &= epAtt - 1 {
addMove(NewMove(bits.TrailingZeros64(epAtt), pos.EP, FlagEP))
}
}
} else {
if !capturesOnly {
single := (pawns >> 8) & empty
double := ((single & (Rank7 >> 8)) >> 8) & empty
for bb := single; bb != 0; bb &= bb - 1 {
to := bits.TrailingZeros64(bb)
if to <= 7 {
addPromos(to+8, to, false)
} else {
addMove(NewMove(to+8, to, FlagQuiet))
}
}
for bb := double; bb != 0; bb &= bb - 1 {
to := bits.TrailingZeros64(bb)
addMove(NewMove(to+16, to, FlagDoublePawn))
}
}
for capL := ((pawns >> 9) &^ FileH) & enemies; capL != 0; capL &= capL - 1 {
to := bits.TrailingZeros64(capL)
if to <= 7 {
addPromos(to+9, to, true)
} else {
addMove(NewMove(to+9, to, FlagCapture))
}
}
for capR := ((pawns >> 7) &^ FileA) & enemies; capR != 0; capR &= capR - 1 {
to := bits.TrailingZeros64(capR)
if to <= 7 {
addPromos(to+7, to, true)
} else {
addMove(NewMove(to+7, to, FlagCapture))
}
}
if pos.EP != -1 {
for epAtt := pawnAttacks[White][pos.EP] & pawns; epAtt != 0; epAtt &= epAtt - 1 {
addMove(NewMove(bits.TrailingZeros64(epAtt), pos.EP, FlagEP))
}
}
}
targetMask := ^pos.Colors[us]
if capturesOnly {
targetMask = enemies
}
for knights := pos.PiecesBB(us, Knight); knights != 0; knights &= knights - 1 {
from := bits.TrailingZeros64(knights)
for att := knightAttacks[from] & targetMask; att != 0; att &= att - 1 {
to := bits.TrailingZeros64(att)
flag := FlagQuiet
if ((uint64(1) << to) & enemies) != 0 {
flag = FlagCapture
}
addMove(NewMove(from, to, flag))
}
}
for diag := pos.PiecesBB(us, Bishop) | pos.PiecesBB(us, Queen); diag != 0; diag &= diag - 1 {
from := bits.TrailingZeros64(diag)
for att := bishopAttacks(from, occ) & targetMask; att != 0; att &= att - 1 {
to := bits.TrailingZeros64(att)
flag := FlagQuiet
if ((uint64(1) << to) & enemies) != 0 {
flag = FlagCapture
}
addMove(NewMove(from, to, flag))
}
}
for ortho := pos.PiecesBB(us, Rook) | pos.PiecesBB(us, Queen); ortho != 0; ortho &= ortho - 1 {
from := bits.TrailingZeros64(ortho)
for att := rookAttacks(from, occ) & targetMask; att != 0; att &= att - 1 {
to := bits.TrailingZeros64(att)
flag := FlagQuiet
if ((uint64(1) << to) & enemies) != 0 {
flag = FlagCapture
}
addMove(NewMove(from, to, flag))
}
}
kFrom := pos.KingSq(us)
for kAtt := kingAttacks[kFrom] & targetMask; kAtt != 0; kAtt &= kAtt - 1 {
to := bits.TrailingZeros64(kAtt)
flag := FlagQuiet
if ((uint64(1) << to) & enemies) != 0 {
flag = FlagCapture
}
addMove(NewMove(kFrom, to, flag))
}
if !capturesOnly {
if us == White {
if (pos.Castle&CastleWK) != 0 && (occ&0x60) == 0 &&
!pos.IsSquareAttacked(4, Black) && !pos.IsSquareAttacked(5, Black) && !pos.IsSquareAttacked(6, Black) {
addMove(NewMove(4, 6, FlagKingCastle))
}
if (pos.Castle&CastleWQ) != 0 && (occ&0x0E) == 0 &&
!pos.IsSquareAttacked(4, Black) && !pos.IsSquareAttacked(3, Black) && !pos.IsSquareAttacked(2, Black) {
addMove(NewMove(4, 2, FlagQueenCastle))
}
} else {
if (pos.Castle&CastleBK) != 0 && (occ&(uint64(0x60)<<56)) == 0 &&
!pos.IsSquareAttacked(60, White) && !pos.IsSquareAttacked(61, White) && !pos.IsSquareAttacked(62, White) {
addMove(NewMove(60, 62, FlagKingCastle))
}
if (pos.Castle&CastleBQ) != 0 && (occ&(uint64(0x0E)<<56)) == 0 &&
!pos.IsSquareAttacked(60, White) && !pos.IsSquareAttacked(59, White) && !pos.IsSquareAttacked(58, White) {
addMove(NewMove(60, 58, FlagQueenCastle))
}
}
}
return count
}
func (pos *Position) ParseUCIMove(uci string) Move {
uci = strings.ToLower(strings.TrimSpace(uci))
var moves [256]Move
count := pos.GenerateMoves(&moves)
for i := 0; i < count; i++ {
if moves[i].String() == uci {
return moves[i]
}
}
return NullMove
}
func Perft(pos *Position, depth int) uint64 {
if depth == 0 {
return 1
}
var moves [256]Move
count := pos.GenerateMoves(&moves)
var nodes uint64
for i := 0; i < count; i++ {
pos.MakeMove(moves[i])
if !pos.InCheck(pos.Side ^ 1) {
nodes += Perft(pos, depth-1)
}
pos.UnmakeMove(moves[i])
}
return nodes
}
// ============================================================================
// 5. ОЦЕНКА ПОЗИЦИИ (NNUE + PeSTO ФОЛЛБЭК)
// ============================================================================
var (
mgValue     = [6]int{82, 337, 365, 477, 1025, 0}
egValue     = [6]int{94, 281, 297, 512, 936, 0}
phaseWeight = [6]int{0, 1, 1, 2, 4, 0}
)
var mgPST = [6][64]int{
{0, 0, 0, 0, 0, 0, 0, 0, -35, -1, -20, -23, -15, 24, 38, -22, -26, -4, -4, -10, 3, 3, 33, -12, -27, -2, -5, 12, 17, 6, 10, -25, -14, 13, 6, 21, 23, 12, 17, -23, -6, 7, 26, 31, 65, 56, 25, -20, 98, 134, 61, 95, 68, 126, 34, -11, 0, 0, 0, 0, 0, 0, 0, 0},
{-105, -21, -58, -33, -17, -28, -19, -23, -29, -53, -12, -3, -1, 18, -14, -19, -23, -9, 12, 10, 19, 17, 25, -16, -13, 4, 16, 13, 28, 19, 21, -8, -9, 17, 19, 53, 37, 69, 18, 22, -47, 60, 37, 65, 84, 129, 73, 44, -73, -41, 72, 36, 23, 62, 7, -17, -167, -89, -34, -49, 61, -97, -15, -107},
{-33, -3, -14, -21, -13, -12, -39, -21, 4, 15, 16, 0, 7, 21, 33, 1, 0, 15, 15, 15, 14, 27, 18, 10, -6, 13, 13, 26, 34, 12, 10, 4, -4, 5, 19, 50, 37, 37, 7, -2, -16, 37, 43, 40, 35, 50, 37, -2, -26, 16, -18, -13, 30, 59, 18, -47, -29, 4, -82, -37, -25, -42, 7, -8},
{-19, -13, 1, 17, 16, 7, -37, -26, -44, -16, -20, -9, -1, 11, -6, -71, -45, -25, -16, -17, 3, 0, -5, -33, -36, -26, -12, -1, 9, -7, 6, -23, -24, -11, 7, 26, 24, 35, -8, -20, -5, 19, 26, 36, 17, 45, 61, 16, 27, 32, 58, 62, 80, 67, 26, 44, 32, 42, 32, 51, 63, 9, 31, 43},
{-1, -18, -9, 10, -15, -25, -31, -50, -35, -8, 11, 2, 8, 15, -3, 1, -14, 2, -11, -2, -5, 2, 14, 5, -9, -26, -9, -10, -2, -4, 3, -3, -27, -27, -16, -16, -1, 17, -2, 1, -13, -17, 7, 8, 29, 56, 47, 57, -24, -39, -5, 1, -16, 57, 28, 54, -28, 0, 29, 12, 59, 44, 43, 45},
{-15, 36, 12, -54, 8, -28, 24, 14, 1, 7, -8, -64, -43, -16, 9, 8, -14, -14, -22, -46, -44, -30, -15, -27, -49, -1, -27, -39, -46, -44, -33, -51, -17, -20, -12, -27, -30, -25, -14, -36, -9, 24, 2, -16, -20, 6, 22, -22, 29, -1, -20, -7, -8, -4, -38, -29, -65, 23, 16, -15, -56, -34, 2, 13},
}
var egPST = [6][64]int{
{0, 0, 0, 0, 0, 0, 0, 0, 13, 8, 8, 10, 13, 0, 2, -7, 4, 7, -6, 1, 0, -5, -1, -8, 13, 9, -3, -7, -7, -8, 3, -1, 32, 24, 13, 5, -2, 4, 17, 17, 94, 100, 85, 67, 56, 53, 82, 84, 178, 173, 158, 134, 147, 132, 165, 187, 0, 0, 0, 0, 0, 0, 0, 0},
{-29, -51, -23, -15, -22, -18, -50, -64, -42, -20, -10, -5, -2, -20, -23, -44, -23, -3, -1, 15, 10, -3, -20, -22, -18, -6, 16, 25, 16, 17, 4, -18, -17, 3, 22, 22, 22, 11, 8, -18, -24, -20, 10, 9, -1, -9, -19, -41, -25, -8, -25, -2, -9, -25, -24, -52, -58, -38, -13, -28, -31, -27, -63, -99},
{-23, -9, -23, -5, -9, -16, -5, -17, -14, -18, -7, -1, 4, -9, -15, -27, -12, -3, 8, 10, 13, 3, -7, -15, -6, 3, 13, 19, 7, 10, -3, -9, -3, 9, 12, 9, 14, 10, 3, 2, 2, -8, 0, -1, -2, 6, 0, 4, -8, -4, 7, -12, -3, -13, -4, -14, -14, -21, -11, -8, -7, -9, -17, -24},
{-9, 2, 3, -1, -5, -13, 4, -20, -6, -6, 0, 2, -9, -9, -11, -3, -4, 0, -5, -1, -7, -12, -8, -16, 3, 5, 8, 4, -5, -6, -8, -11, 4, 3, 13, 1, 2, 1, -1, 2, 7, 7, 7, 5, 4, -3, -5, -3, 11, 13, 13, 11, -3, 3, 8, 3, 13, 10, 18, 15, 12, 12, 8, 5},
{-33, -28, -22, -43, -5, -32, -20, -41, -22, -23, -30, -16, -16, -23, -36, -32, -16, -27, 15, 6, 9, 17, 10, 5, -18, 28, 19, 47, 31, 34, 39, 23, 3, 22, 24, 45, 57, 40, 57, 36, -20, 6, 9, 49, 47, 35, 19, 9, -17, 20, 32, 41, 58, 25, 30, 0, -9, 22, 22, 27, 27, 19, 10, 20},
{-53, -34, -21, -11, -28, -14, -24, -43, -27, -11, 4, 13, 14, 4, -5, -17, -19, -3, 11, 21, 23, 16, 7, -9, -18, -4, 21, 24, 27, 23, 9, -11, -8, 22, 24, 27, 26, 33, 26, 3, 10, 17, 23, 15, 20, 45, 44, 13, -12, 17, 14, 17, 17, 38, 23, 11, -74, -35, -18, -18, -11, 15, 4, -17},
}
func Evaluate(pos *Position) int {
if globalNet != nil {
if !pos.Acc.Stack[0].Computed {
pos.Acc.Refresh(globalNet, pos)
}
pos.Acc.EnsureUpdated(globalNet)
score := globalNet.Forward(&pos.Acc.Stack[pos.Acc.Ply], pos.Side)
if score > MateThreshold {
return MateThreshold
}
if score < -MateThreshold {
return -MateThreshold
}
return score
}
var mgW, mgB, egW, egB, phase int
for p := Pawn; p <= King; p++ {
for bb := pos.PiecesBB(White, p); bb != 0; bb &= bb - 1 {
sq := bits.TrailingZeros64(bb)
mgW += mgValue[p] + mgPST[p][sq]
egW += egValue[p] + egPST[p][sq]
phase += phaseWeight[p]
}
for bb := pos.PiecesBB(Black, p); bb != 0; bb &= bb - 1 {
sq := bits.TrailingZeros64(bb)
mgB += mgValue[p] + mgPST[p][sq^56]
egB += egValue[p] + egPST[p][sq^56]
phase += phaseWeight[p]
}
}
if bits.OnesCount64(pos.PiecesBB(White, Bishop)) >= 2 {
mgW += 30
egW += 50
}
if bits.OnesCount64(pos.PiecesBB(Black, Bishop)) >= 2 {
mgB += 30
egB += 50
}
if phase > 24 {
phase = 24
}
score := ((mgW-mgB)phase + (egW-egB)(24-phase)) / 24
if pos.Side == Black {
score = -score
}
return score
}
// ============================================================================
// 6. UCI-ПРОТОКОЛ И ТОЧКА ВХОДА
// ============================================================================
func main() {
initAll()
if checkCLIModes(os.Args) || ParsePuzzleCLI(os.Args) {
return
}
pos := NewStartPos()
tt := NewTranspositionTable(64)
searcher := NewSearcher(tt)
scanner := bufio.NewScanner(os.Stdin)
scanner.Buffer(make([]byte, 10241024), 10241024)
for scanner.Scan() {
line := strings.TrimSpace(scanner.Text())
if line == "" {
continue
}
tokens := strings.Fields(line)
switch tokens[0] {
case "uci":
fmt.Println("id name AlphaFish-Go 2.0")
fmt.Println("id author AlphaFish Team")
fmt.Println("option name Hash type spin default 64 min 1 max 4096")
fmt.Println("option name Threads type spin default 1 min 1 max 32")
fmt.Println("option name EvalFile type string default noksiy.nnue")
fmt.Println("option name BookFile type string default book.bin")
fmt.Println("option name OwnBook type check default true")
fmt.Println("option name SyzygyEnabled type check default true")
fmt.Println("uciok")
case "isready":
fmt.Println("readyok")
case "setoption":
var name, val string
for i := 1; i < len(tokens); i++ {
if tokens[i] == "name" && i+1 < len(tokens) {
name = strings.ToLower(tokens[i+1])
} else if tokens[i] == "value" && i+1 < len(tokens) {
val = strings.Join(tokens[i+1:], " ")
break
}
}
switch name {
case "hash":
if mb, err := strconv.Atoi(val); err == nil && mb > 0 {
tt = NewTranspositionTable(mb)
searcher.TT = tt
}
case "threads":
if t, err := strconv.Atoi(val); err == nil && t >= 1 && t <= 32 {
searcher.Threads = t
}
case "evalfile":
evalFilePath = val
if err := LoadNNUE(evalFilePath); err == nil {
pos.Acc.Stack[0].Computed = false
fmt.Printf("info string loaded NNUE %s\n", evalFilePath)
} else {
fmt.Printf("info string failed to load NNUE %s: %v\n", evalFilePath, err)
}
case "bookfile":
bookFilePath = val
if err := LoadPolyglotBook(bookFilePath); err == nil {
fmt.Printf("info string loaded book %s (%d entries)\n", bookFilePath, len(polyglotBook))
}
case "ownbook":
useBook = (strings.ToLower(val) == "true")
case "syzygyenabled":
globalSyzygy.enabled = (strings.ToLower(val) == "true")
}
case "ucinewgame":
tt.Clear()
pos = NewStartPos()
case "position":
idx := 1
if idx < len(tokens) && tokens[idx] == "startpos" {
pos = NewStartPos()
idx++
} else if idx < len(tokens) && tokens[idx] == "fen" {
idx++
var fenParts []string
for idx < len(tokens) && tokens[idx] != "moves" {
fenParts = append(fenParts, tokens[idx])
idx++
}
pos = ParseFEN(strings.Join(fenParts, " "))
} else {
pos = NewStartPos()
}
if idx < len(tokens) && tokens[idx] == "moves" {
idx++
for ; idx < len(tokens); idx++ {
mv := pos.ParseUCIMove(tokens[idx])
if mv != NullMove {
pos.MakeMove(mv)
}
}
}
case "go":
lim := SearchLimits{MaxDepth: 64}
var wtime, btime, winc, binc, movetime, movestogo int
infinite := false
for i := 1; i < len(tokens); i++ {
switch tokens[i] {
case "wtime":
if i+1 < len(tokens) {
wtime, _ = strconv.Atoi(tokens[i+1])
i++
}
case "btime":
if i+1 < len(tokens) {
btime, _ = strconv.Atoi(tokens[i+1])
i++
}
case "winc":
if i+1 < len(tokens) {
winc, _ = strconv.Atoi(tokens[i+1])
i++
}
case "binc":
if i+1 < len(tokens) {
binc, _ = strconv.Atoi(tokens[i+1])
i++
}
case "movetime":
if i+1 < len(tokens) {
movetime, _ = strconv.Atoi(tokens[i+1])
i++
}
case "movestogo":
if i+1 < len(tokens) {
movestogo, _ = strconv.Atoi(tokens[i+1])
i++
}
case "depth":
if i+1 < len(tokens) {
lim.MaxDepth, _ = strconv.Atoi(tokens[i+1])
i++
}
case "infinite":
infinite = true
}
}
if !infinite {
if movetime > 0 {
lim.HardLimit = time.Duration(movetime) * time.Millisecond
lim.SoftLimit = lim.HardLimit
} else {
myTime, myInc := wtime, winc
if pos.Side == Black {
myTime, myInc = btime, binc
}
if myTime > 0 {
mtg := 25
if movestogo > 0 {
mtg = movestogo
}
alloc := myTime/mtg + myInc3/4
if alloc > myTime/2 {
alloc = myTime / 2
}
if alloc < 10 {
alloc = 10
}
lim.SoftLimit = time.Duration(alloc) * time.Millisecond
lim.HardLimit = time.Duration(alloc3) * time.Millisecond
if lim.HardLimit > time.Duration(myTime-30)*time.Millisecond {
lim.HardLimit = time.Duration(max(10, myTime-30)) * time.Millisecond
}
}
}
}
go func(p Position, l SearchLimits) {
bm := searcher.Think(&p, l)
fmt.Printf("bestmove %s\n", bm.String())
}(pos, lim)
case "stop":
searcher.Stop()
case "perft":
depth := 5
if len(tokens) > 1 {
if d, err := strconv.Atoi(tokens[1]); err == nil {
depth = d
}
}
start := time.Now()
nodes := Perft(&pos, depth)
elapsed := time.Since(start)
nps := uint64(0)
if elapsed.Seconds() > 0 {
nps = uint64(float64(nodes) / elapsed.Seconds())
}
fmt.Printf("Perft(%d): %d nodes in %v (%d nps)\n", depth, nodes, elapsed, nps)
case "bench":
prevBook := useBook
prevTb := globalSyzygy.enabled
useBook = false
globalSyzygy.enabled = false
fens := []string{
"rnbqkbnr/pppppppp/8/8/8/8/PPPPPPPP/RNBQKBNR w KQkq - 0 1",
"r3k2r/p1ppqpb1/bn2pnp1/3PN3/1p2P3/2N2Q1p/PPPBBPPP/R3K2R w KQkq - 0 1",
"8/2p5/3p4/KP5r/1R3p1k/8/4P1P1/8 w - - 0 1",
"r3k2r/Pppp1ppp/1b3nbN/nP6/BBP1P3/q4N2/Pp1P2PP/R2Q1RK1 w kq - 0 1",
}
start := time.Now()
var total uint64
for _, f := range fens {
p := ParseFEN(f)
searcher.Think(&p, SearchLimits{MaxDepth: 8})
total += searcher.nodes.Load()
}
elapsed := time.Since(start)
nps := uint64(float64(total) / max(0.001, elapsed.Seconds()))
fmt.Printf("Bench: %d nodes in %v (%d nps)\n", total, elapsed, nps)
useBook = prevBook
globalSyzygy.enabled = prevTb
case "quit":
searcher.Stop()
return
}
}
}
