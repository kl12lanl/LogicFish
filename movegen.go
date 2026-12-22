package main

import (
	"math/bits"
	"strings"
)

const (
	FileA uint64 = 0x0101010101010101
	FileB uint64 = FileA << 1
	FileG uint64 = FileA << 6
	FileH uint64 = FileA << 7

	Rank1 uint64 = 0x00000000000000FF
	Rank2 uint64 = Rank1 << 8
	Rank7 uint64 = Rank1 << 48
	Rank8 uint64 = Rank1 << 56
)

var (
	pawnAttacks   [2][64]uint64
	knightAttacks [64]uint64
	kingAttacks   [64]uint64
)

func initAttackTables() {
	for sq := 0; sq < 64; sq++ {
		b := uint64(1) << sq

		// Пешки (атаки)
		pawnAttacks[White][sq] = ((b << 7) &^ FileH) | ((b << 9) &^ FileA)
		pawnAttacks[Black][sq] = ((b >> 9) &^ FileH) | ((b >> 7) &^ FileA)

		// Конь
		n := ((b << 17) &^ FileA) | ((b << 15) &^ FileH) |
			((b << 10) &^ (FileA | FileB)) | ((b << 6) &^ (FileG | FileH)) |
			((b >> 15) &^ FileA) | ((b >> 17) &^ FileH) |
			((b >> 6) &^ (FileA | FileB)) | ((b >> 10) &^ (FileG | FileH))
		knightAttacks[sq] = n

		// Король
		k := ((b << 1) &^ FileA) | ((b >> 1) &^ FileH) | (b << 8) | (b >> 8) |
			((b << 9) &^ FileA) | ((b << 7) &^ FileH) |
			((b >> 7) &^ FileA) | ((b >> 9) &^ FileH)
		kingAttacks[sq] = k
	}
}

func bishopAttacks(sq int, occ uint64) uint64 {
	var attacks uint64
	r0, f0 := sq/8, sq%8

	for r, f := r0+1, f0+1; r < 8 && f < 8; r, f = r+1, f+1 {
		bit := uint64(1) << (r*8 + f)
		attacks |= bit
		if (occ & bit) != 0 {
			break
		}
	}
	for r, f := r0+1, f0-1; r < 8 && f >= 0; r, f = r+1, f-1 {
		bit := uint64(1) << (r*8 + f)
		attacks |= bit
		if (occ & bit) != 0 {
			break
		}
	}
	for r, f := r0-1, f0+1; r >= 0 && f < 8; r, f = r-1, f+1 {
		bit := uint64(1) << (r*8 + f)
		attacks |= bit
		if (occ & bit) != 0 {
			break
		}
	}
	for r, f := r0-1, f0-1; r >= 0 && f >= 0; r, f = r-1, f-1 {
		bit := uint64(1) << (r*8 + f)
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
		bit := uint64(1) << (r*8 + f0)
		attacks |= bit
		if (occ & bit) != 0 {
			break
		}
	}
	for r := r0 - 1; r >= 0; r-- {
		bit := uint64(1) << (r*8 + f0)
		attacks |= bit
		if (occ & bit) != 0 {
			break
		}
	}
	for f := f0 + 1; f < 8; f++ {
		bit := uint64(1) << (r0*8 + f)
		attacks |= bit
		if (occ & bit) != 0 {
			break
		}
	}
	for f := f0 - 1; f >= 0; f-- {
		bit := uint64(1) << (r0*8 + f)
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
	diag := pos.PiecesBB(bySide, Bishop) | pos.PiecesBB(bySide, Queen)
	if (bishopAttacks(sq, occ) & diag) != 0 {
		return true
	}
	ortho := pos.PiecesBB(bySide, Rook) | pos.PiecesBB(bySide, Queen)
	if (rookAttacks(sq, occ) & ortho) != 0 {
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

	// 1. Пешки
	pawns := pos.PiecesBB(us, Pawn)
	if us == White {
		if !capturesOnly {
			single := (pawns << 8) & empty
			double := ((single & (Rank2 << 8)) << 8) & empty

			bb := single
			for bb != 0 {
				to := bits.TrailingZeros64(bb)
				bb &= bb - 1
				from := to - 8
				if to >= 56 {
					addPromos(from, to, false)
				} else {
					addMove(NewMove(from, to, FlagQuiet))
				}
			}
			bb = double
			for bb != 0 {
				to := bits.TrailingZeros64(bb)
				bb &= bb - 1
				addMove(NewMove(to-16, to, FlagDoublePawn))
			}
		}

		// Взятия пешками белых
		capL := ((pawns << 7) &^ FileH) & enemies
		for capL != 0 {
			to := bits.TrailingZeros64(capL)
			capL &= capL - 1
			if to >= 56 {
				addPromos(to-7, to, true)
			} else {
				addMove(NewMove(to-7, to, FlagCapture))
			}
		}
		capR := ((pawns << 9) &^ FileA) & enemies
		for capR != 0 {
			to := bits.TrailingZeros64(capR)
			capR &= capR - 1
			if to >= 56 {
				addPromos(to-9, to, true)
			} else {
				addMove(NewMove(to-9, to, FlagCapture))
			}
		}
		if pos.EP != -1 {
			epAttackers := pawnAttacks[Black][pos.EP] & pawns
			for epAttackers != 0 {
				from := bits.TrailingZeros64(epAttackers)
				epAttackers &= epAttackers - 1
				addMove(NewMove(from, pos.EP, FlagEP))
			}
		}
	} else {
		if !capturesOnly {
			single := (pawns >> 8) & empty
			double := ((single & (Rank7 >> 8)) >> 8) & empty

			bb := single
			for bb != 0 {
				to := bits.TrailingZeros64(bb)
				bb &= bb - 1
				from := to + 8
				if to <= 7 {
					addPromos(from, to, false)
				} else {
					addMove(NewMove(from, to, FlagQuiet))
				}
			}
			bb = double
			for bb != 0 {
				to := bits.TrailingZeros64(bb)
				bb &= bb - 1
				addMove(NewMove(to+16, to, FlagDoublePawn))
			}
		}

		// Взятия пешками чёрных
		capL := ((pawns >> 9) &^ FileH) & enemies
		for capL != 0 {
			to := bits.TrailingZeros64(capL)
			capL &= capL - 1
			if to <= 7 {
				addPromos(to+9, to, true)
			} else {
				addMove(NewMove(to+9, to, FlagCapture))
			}
		}
		capR := ((pawns >> 7) &^ FileA) & enemies
		for capR != 0 {
			to := bits.TrailingZeros64(capR)
			capR &= capR - 1
			if to <= 7 {
				addPromos(to+7, to, true)
			} else {
				addMove(NewMove(to+7, to, FlagCapture))
			}
		}
		if pos.EP != -1 {
			epAttackers := pawnAttacks[White][pos.EP] & pawns
			for epAttackers != 0 {
				from := bits.TrailingZeros64(epAttackers)
				epAttackers &= epAttackers - 1
				addMove(NewMove(from, pos.EP, FlagEP))
			}
		}
	}

	targetMask := ^pos.Colors[us]
	if capturesOnly {
		targetMask = enemies
	}

	// 2. Кони
	knights := pos.PiecesBB(us, Knight)
	for knights != 0 {
		from := bits.TrailingZeros64(knights)
		knights &= knights - 1
		attacks := knightAttacks[from] & targetMask
		for attacks != 0 {
			to := bits.TrailingZeros64(attacks)
			attacks &= attacks - 1
			flag := FlagQuiet
			if ((uint64(1) << to) & enemies) != 0 {
				flag = FlagCapture
			}
			addMove(NewMove(from, to, flag))
		}
	}

	// 3. Слоны и ферзи (диагонали)
	diagPieces := pos.PiecesBB(us, Bishop) | pos.PiecesBB(us, Queen)
	for diagPieces != 0 {
		from := bits.TrailingZeros64(diagPieces)
		diagPieces &= diagPieces - 1
		attacks := bishopAttacks(from, occ) & targetMask
		for attacks != 0 {
			to := bits.TrailingZeros64(attacks)
			attacks &= attacks - 1
			flag := FlagQuiet
			if ((uint64(1) << to) & enemies) != 0 {
				flag = FlagCapture
			}
			addMove(NewMove(from, to, flag))
		}
	}

	// 4. Ладьи и ферзи (вертикали/горизонтали)
	orthoPieces := pos.PiecesBB(us, Rook) | pos.PiecesBB(us, Queen)
	for orthoPieces != 0 {
		from := bits.TrailingZeros64(orthoPieces)
		orthoPieces &= orthoPieces - 1
		attacks := rookAttacks(from, occ) & targetMask
		for attacks != 0 {
			to := bits.TrailingZeros64(attacks)
			attacks &= attacks - 1
			flag := FlagQuiet
			if ((uint64(1) << to) & enemies) != 0 {
				flag = FlagCapture
			}
			addMove(NewMove(from, to, flag))
		}
	}

	// 5. Король + рокировки
	kFrom := pos.KingSq(us)
	kAttacks := kingAttacks[kFrom] & targetMask
	for kAttacks != 0 {
		to := bits.TrailingZeros64(kAttacks)
		kAttacks &= kAttacks - 1
		flag := FlagQuiet
		if ((uint64(1) << to) & enemies) != 0 {
			flag = FlagCapture
		}
		addMove(NewMove(kFrom, to, flag))
	}

	if !capturesOnly {
		if us == White {
			if (pos.Castle&CastleWK) != 0 && (occ&0x60) == 0 {
				if !pos.IsSquareAttacked(4, Black) && !pos.IsSquareAttacked(5, Black) && !pos.IsSquareAttacked(6, Black) {
					addMove(NewMove(4, 6, FlagKingCastle))
				}
			}
			if (pos.Castle&CastleWQ) != 0 && (occ&0x0E) == 0 {
				if !pos.IsSquareAttacked(4, Black) && !pos.IsSquareAttacked(3, Black) && !pos.IsSquareAttacked(2, Black) {
					addMove(NewMove(4, 2, FlagQueenCastle))
				}
			}
		} else {
			if (pos.Castle&CastleBK) != 0 && (occ&(uint64(0x60)<<56)) == 0 {
				if !pos.IsSquareAttacked(60, White) && !pos.IsSquareAttacked(61, White) && !pos.IsSquareAttacked(62, White) {
					addMove(NewMove(60, 62, FlagKingCastle))
				}
			}
			if (pos.Castle&CastleBQ) != 0 && (occ&(uint64(0x0E)<<56)) == 0 {
				if !pos.IsSquareAttacked(60, White) && !pos.IsSquareAttacked(59, White) && !pos.IsSquareAttacked(58, White) {
					addMove(NewMove(60, 58, FlagQueenCastle))
				}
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
