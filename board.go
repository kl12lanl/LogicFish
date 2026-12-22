package main

import (
	"fmt"
	"math/bits"
	"strings"
)

const (
	White = 0
	Black = 1
)

const (
	Pawn   = 0
	Knight = 1
	Bishop = 2
	Rook   = 3
	Queen  = 4
	King   = 5
	None   = 6
)

// Флаги хода (4 бита)
const (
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
)

// Права рокировки
const (
	CastleWK uint8 = 1
	CastleWQ uint8 = 2
	CastleBK uint8 = 4
	CastleBQ uint8 = 8
)

// Move упакован в uint16: from(6) | to(6) | flags(4)
type Move uint16

const NullMove Move = 0

func NewMove(from, to int, flags uint16) Move {
	return Move((flags&0xF)<<12 | uint16(to&0x3F)<<6 | uint16(from&0x3F))
}

func (m Move) From() int     { return int(m & 0x3F) }
func (m Move) To() int       { return int((m >> 6) & 0x3F) }
func (m Move) Flags() uint16 { return uint16(m>>12) & 0xF }

func (m Move) IsCapture() bool   { return (m.Flags() & 4) != 0 }
func (m Move) IsPromotion() bool { return (m.Flags() & 8) != 0 }
func (m Move) IsEP() bool        { return m.Flags() == FlagEP }
func (m Move) IsCastle() bool    { return m.Flags() == FlagKingCastle || m.Flags() == FlagQueenCastle }

func (m Move) PromoPiece() int {
	return int(m.Flags()&3) + Knight
}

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
	Captured   int
	Castle     uint8
	EP         int
	HalfMove   int
	Hash       uint64
}

type Position struct {
	Pieces   [6]uint64
	Colors   [2]uint64
	Mailbox  [64]int // 0..5 белые, 6..11 чёрные, 12 = пусто
	Side     int
	Castle   uint8
	EP       int // -1 если нет
	HalfMove int
	FullMove int
	Hash     uint64
	History  [512]UndoState
	HistPly  int
}

var (
	zobristPieces [12][64]uint64
	zobristCastle [16]uint64
	zobristEP     [64]uint64
	zobristSide   uint64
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

func initZobrist() {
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
}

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
				color := idx / 6
				piece := idx % 6
				pos.putPiece(color, piece, sq)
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

	pos.recomputeHash()
	return pos
}

func (pos *Position) PiecesBB(color, piece int) uint64 {
	return pos.Colors[color] & pos.Pieces[piece]
}

func (pos *Position) Occupied() uint64 {
	return pos.Colors[0] | pos.Colors[1]
}

func (pos *Position) KingSq(color int) int {
	return bits.TrailingZeros64(pos.PiecesBB(color, King))
}

func (pos *Position) putPiece(color, piece, sq int) {
	bit := uint64(1) << sq
	pos.Colors[color] |= bit
	pos.Pieces[piece] |= bit
	code := color*6 + piece
	pos.Mailbox[sq] = code
	pos.Hash ^= zobristPieces[code][sq]
}

func (pos *Position) removePiece(color, piece, sq int) {
	bit := uint64(1) << sq
	pos.Colors[color] ^= bit
	pos.Pieces[piece] ^= bit
	code := color*6 + piece
	pos.Mailbox[sq] = 12
	pos.Hash ^= zobristPieces[code][sq]
}

func (pos *Position) recomputeHash() {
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
		pos.removePiece(them, Pawn, capSq)
	} else if captured != None {
		pos.removePiece(them, captured, to)
	}

	pos.removePiece(us, piece, from)
	if m.IsPromotion() {
		pos.putPiece(us, m.PromoPiece(), to)
	} else {
		pos.putPiece(us, piece, to)
	}

	if flags == FlagKingCastle {
		if us == White {
			pos.removePiece(White, Rook, 7)
			pos.putPiece(White, Rook, 5)
		} else {
			pos.removePiece(Black, Rook, 63)
			pos.putPiece(Black, Rook, 61)
		}
	} else if flags == FlagQueenCastle {
		if us == White {
			pos.removePiece(White, Rook, 0)
			pos.putPiece(White, Rook, 3)
		} else {
			pos.removePiece(Black, Rook, 56)
			pos.putPiece(Black, Rook, 59)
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
			pos.removePiece(White, Rook, 5)
			pos.putPiece(White, Rook, 7)
		} else {
			pos.removePiece(Black, Rook, 61)
			pos.putPiece(Black, Rook, 63)
		}
	} else if flags == FlagQueenCastle {
		if us == White {
			pos.removePiece(White, Rook, 3)
			pos.putPiece(White, Rook, 0)
		} else {
			pos.removePiece(Black, Rook, 59)
			pos.putPiece(Black, Rook, 56)
		}
	}

	if m.IsPromotion() {
		pos.removePiece(us, m.PromoPiece(), to)
		pos.putPiece(us, Pawn, from)
	} else {
		piece := pos.Mailbox[to] % 6
		pos.removePiece(us, piece, to)
		pos.putPiece(us, piece, from)
	}

	if m.IsEP() {
		capSq := to - 8
		if us == White {
			capSq = to + 8
		}
		pos.putPiece(them, Pawn, capSq)
	} else if undo.Captured != None {
		pos.putPiece(them, undo.Captured, to)
	}

	pos.Hash = undo.Hash
}
