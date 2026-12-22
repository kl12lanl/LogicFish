package main

import "math/bits"

var (
	rookMasks   [64]uint64
	bishopMasks [64]uint64
	rookMagics  [64]uint64
	bishopMagics [64]uint64
	rookShifts  [64]uint
	bishopShifts [64]uint
	rookTable   [64][]uint64
	bishopTable [64][]uint64
)

func initMagics() {
	seed := uint64(0x1020304050607080)
	randU64 := func() uint64 {
		seed ^= seed << 13
		seed ^= seed >> 7
		seed ^= seed << 17
		return seed
	}
	sparseRand := func() uint64 {
		return randU64() & randU64() & randU64()
	}

	for sq := 0; sq < 64; sq++ {
		rookMasks[sq] = maskRook(sq)
		bishopMasks[sq] = maskBishop(sq)

		rBits := bits.OnesCount64(rookMasks[sq])
		bBits := bits.OnesCount64(bishopMasks[sq])
		rookShifts[sq] = uint(64 - rBits)
		bishopShifts[sq] = uint(64 - bBits)

		rSize := 1 << rBits
		bSize := 1 << bBits
		rookTable[sq] = make([]uint64, rSize)
		bishopTable[sq] = make([]uint64, bSize)

		// Генерация всех подмножеств блокеров для ладьи
		rOcc := make([]uint64, rSize)
		rAtt := make([]uint64, rSize)
		for i := 0; i < rSize; i++ {
			rOcc[i] = indexToOcc(i, rBits, rookMasks[sq])
			rAtt[i] = slowRookAttacks(sq, rOcc[i])
		}
		for {
			magic := sparseRand()
			if bits.OnesCount64((rookMasks[sq]*magic)&0xFF00000000000000) < 6 {
				continue
			}
			for i := range rookTable[sq] {
				rookTable[sq][i] = 0
			}
			ok := true
			for i := 0; i < rSize; i++ {
				idx := (rOcc[i] * magic) >> rookShifts[sq]
				if rookTable[sq][idx] == 0 {
					rookTable[sq][idx] = rAtt[i]
				} else if rookTable[sq][idx] != rAtt[i] {
					ok = false
					break
				}
			}
			if ok {
				rookMagics[sq] = magic
				break
			}
		}

		// Генерация всех подмножеств блокеров для слона
		bOcc := make([]uint64, bSize)
		bAtt := make([]uint64, bSize)
		for i := 0; i < bSize; i++ {
			bOcc[i] = indexToOcc(i, bBits, bishopMasks[sq])
			bAtt[i] = slowBishopAttacks(sq, bOcc[i])
		}
		for {
			magic := sparseRand()
			if bits.OnesCount64((bishopMasks[sq]*magic)&0xFF00000000000000) < 6 {
				continue
			}
			for i := range bishopTable[sq] {
				bishopTable[sq][i] = 0
			}
			ok := true
			for i := 0; i < bSize; i++ {
				idx := (bOcc[i] * magic) >> bishopShifts[sq]
				if bishopTable[sq][idx] == 0 {
					bishopTable[sq][idx] = bAtt[i]
				} else if bishopTable[sq][idx] != bAtt[i] {
					ok = false
					break
				}
			}
			if ok {
				bishopMagics[sq] = magic
				break
			}
		}
	}
}

func bishopAttacks(sq int, occ uint64) uint64 {
	occ &= bishopMasks[sq]
	occ *= bishopMagics[sq]
	occ >>= bishopShifts[sq]
	return bishopTable[sq][occ]
}

func rookAttacks(sq int, occ uint64) uint64 {
	occ &= rookMasks[sq]
	occ *= rookMagics[sq]
	occ >>= rookShifts[sq]
	return rookTable[sq][occ]
}

func maskRook(sq int) uint64 {
	var res uint64
	r0, f0 := sq/8, sq%8
	for r := r0 + 1; r <= 6; r++ {
		res |= uint64(1) << (r*8 + f0)
	}
	for r := r0 - 1; r >= 1; r-- {
		res |= uint64(1) << (r*8 + f0)
	}
	for f := f0 + 1; f <= 6; f++ {
		res |= uint64(1) << (r0*8 + f)
	}
	for f := f0 - 1; f >= 1; f-- {
		res |= uint64(1) << (r0*8 + f)
	}
	return res
}

func maskBishop(sq int) uint64 {
	var res uint64
	r0, f0 := sq/8, sq%8
	for r, f := r0+1, f0+1; r <= 6 && f <= 6; r, f = r+1, f+1 {
		res |= uint64(1) << (r*8 + f)
	}
	for r, f := r0+1, f0-1; r <= 6 && f >= 1; r, f = r+1, f-1 {
		res |= uint64(1) << (r*8 + f)
	}
	for r, f := r0-1, f0+1; r >= 1 && f <= 6; r, f = r-1, f+1 {
		res |= uint64(1) << (r*8 + f)
	}
	for r, f := r0-1, f0-1; r >= 1 && f >= 1; r, f = r-1, f-1 {
		res |= uint64(1) << (r*8 + f)
	}
	return res
}

func indexToOcc(index, numBits int, mask uint64) uint64 {
	var occ uint64
	for i := 0; i < numBits; i++ {
		sq := bits.TrailingZeros64(mask)
		mask &= mask - 1
		if (index & (1 << i)) != 0 {
			occ |= uint64(1) << sq
		}
	}
	return occ
}

func slowRookAttacks(sq int, occ uint64) uint64 {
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

func slowBishopAttacks(sq int, occ uint64) uint64 {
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
