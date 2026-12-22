package main

import (
	"encoding/binary"
	"io"
	"os"
)

const (
	NumFeatures = 768 // 12 типов фигур (0..11) * 64 клетки
	HiddenSize  = 256 // Для перехода на SCReLU 512 поменять на 512
	MaxAccPly   = 132

	QA        int32 = 255
	QB        int32 = 64
	NnueScale int32 = 400
	UseSCReLU       = false // true = SCReLU, false = CReLU
)

// NnueNet хранит квантованные веса сети (только для чтения всеми горутинами Lazy SMP)
type NnueNet struct {
	FeatureWeights [NumFeatures * HiddenSize]int16
	FeatureBias    [HiddenSize]int16
	OutputWeights  [HiddenSize * 2]int16
	OutputBias     int32
}

var globalNet *NnueNet

// LoadNNUE загружает бинарный файл весов little-endian (int16 / int32)
func LoadNNUE(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	net := &NnueNet{}
	if err := binary.Read(f, binary.LittleEndian, &net.FeatureWeights); err != nil {
		return err
	}
	if err := binary.Read(f, binary.LittleEndian, &net.FeatureBias); err != nil {
		return err
	}
	if err := binary.Read(f, binary.LittleEndian, &net.OutputWeights); err != nil {
		return err
	}
	if err := binary.Read(f, binary.LittleEndian, &net.OutputBias); err != nil && err != io.EOF {
		return err
	}

	globalNet = net
	return nil
}

// Accumulator хранит скрытый слой для белых и чёрных на одной глубине поиска
type Accumulator struct {
	White    [HiddenSize]int16
	Black    [HiddenSize]int16
	Computed bool
}

// DirtyPieces описывает изменения фич за один полуход (макс. 2 снятия и 2 добавления при рокировке)
type DirtyPieces struct {
	SubW     [2]int
	SubB     [2]int
	SubCount int

	AddW     [2]int
	AddB     [2]int
	AddCount int
}

func (dp *DirtyPieces) Clear() {
	dp.SubCount = 0
	dp.AddCount = 0
}

func (dp *DirtyPieces) PushSub(fw, fb int) {
	dp.SubW[dp.SubCount] = fw
	dp.SubB[dp.SubCount] = fb
	dp.SubCount++
}

func (dp *DirtyPieces) PushAdd(fw, fb int) {
	dp.AddW[dp.AddCount] = fw
	dp.AddB[dp.AddCount] = fb
	dp.AddCount++
}

// AccumulatorStack — локальный стек аккумуляторов для каждого потока поиска (SearchWorker)
type AccumulatorStack struct {
	Stack [MaxAccPly]Accumulator
	Dirty [MaxAccPly]DirtyPieces
	Ply   int
}

func featureIndices(code, sq int) (int, int) {
	color := code / 6 // 0 = White, 1 = Black
	piece := code % 6 // 0..5 (Pawn..King)
	fw := (color*6+piece)*64 + sq
	fb := ((color^1)*6+piece)*64 + (sq ^ 56)
	return fw, fb
}

// Refresh полностью пересчитывает корневой аккумулятор по pos.Mailbox
func (as *AccumulatorStack) Refresh(net *NnueNet, pos *Position) {
	as.Ply = 0
	acc := &as.Stack[0]
	acc.White = net.FeatureBias
	acc.Black = net.FeatureBias

	for sq := 0; sq < 64; sq++ {
		code := pos.Mailbox[sq]
		if code != 12 {
			fw, fb := featureIndices(code, sq)
			offW := fw * HiddenSize
			offB := fb * HiddenSize
			for i := 0; i < HiddenSize; i++ {
				acc.White[i] += net.FeatureWeights[offW+i]
				acc.Black[i] += net.FeatureWeights[offB+i]
			}
		}
	}
	acc.Computed = true
}

// EnsureUpdated лениво догоняет стек до текущего Ply перед вызовом Forward
func (as *AccumulatorStack) EnsureUpdated(net *NnueNet) {
	if as.Stack[as.Ply].Computed {
		return
	}

	idx := as.Ply
	for idx > 0 && !as.Stack[idx].Computed {
		idx--
	}

	for idx < as.Ply {
		next := idx + 1
		prev := &as.Stack[idx]
		curr := &as.Stack[next]
		dp := &as.Dirty[next]

		curr.White = prev.White
		curr.Black = prev.Black

		for s := 0; s < dp.SubCount; s++ {
			offW := dp.SubW[s] * HiddenSize
			offB := dp.SubB[s] * HiddenSize
			for i := 0; i < HiddenSize; i++ {
				curr.White[i] -= net.FeatureWeights[offW+i]
				curr.Black[i] -= net.FeatureWeights[offB+i]
			}
		}

		for a := 0; a < dp.AddCount; a++ {
			offW := dp.AddW[a] * HiddenSize
			offB := dp.AddB[a] * HiddenSize
			for i := 0; i < HiddenSize; i++ {
				curr.White[i] += net.FeatureWeights[offW+i]
				curr.Black[i] += net.FeatureWeights[offB+i]
			}
		}

		curr.Computed = true
		idx = next
	}
}

// Forward вычисляет итоговую оценку в сантипешках с точки зрения ходящей стороны
func (net *NnueNet) Forward(acc *Accumulator, side int) int {
	usAcc := &acc.White
	themAcc := &acc.Black
	if side == Black {
		usAcc = &acc.Black
		themAcc = &acc.White
	}

	var sum int32
	if UseSCReLU {
		for i := 0; i < HiddenSize; i++ {
			vUs := clampI32(int32(usAcc[i]), 0, QA)
			vThem := clampI32(int32(themAcc[i]), 0, QA)
			sum += (vUs * vUs) * int32(net.OutputWeights[i])
			sum += (vThem * vThem) * int32(net.OutputWeights[HiddenSize+i])
		}
		sum = (sum/QA + net.OutputBias) * NnueScale / (QA * QB)
	} else {
		for i := 0; i < HiddenSize; i++ {
			vUs := clampI32(int32(usAcc[i]), 0, QA)
			vThem := clampI32(int32(themAcc[i]), 0, QA)
			sum += vUs * int32(net.OutputWeights[i])
			sum += vThem * int32(net.OutputWeights[HiddenSize+i])
		}
		sum = (sum + net.OutputBias) * NnueScale / (QA * QB)
	}

	return int(sum)
}

func clampI32(v, lo, hi int32) int32 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
