package main

import (
	"bufio"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"time"
)

type TuneSample struct {
	Pos    Position
	Result float64 // 1.0 = победа белых, 0.5 = ничья, 0.0 = победа чёрных
}

// LoadEPDDataset загружает позиции формата "<FEN> c9 \"1-0\";" или "<FEN> | 0.5"
func LoadEPDDataset(path string, maxSamples int) ([]TuneSample, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var samples []TuneSample
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		if maxSamples > 0 && len(samples) >= maxSamples {
			break
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		var fen string
		var res float64

		if strings.Contains(line, "|") {
			parts := strings.Split(line, "|")
			fen = strings.TrimSpace(parts[0])
			val, err := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
			if err != nil {
				continue
			}
			res = val
		} else if strings.Contains(line, "1-0") {
			fen = strings.Split(line, "c9")[0]
			res = 1.0
		} else if strings.Contains(line, "0-1") {
			fen = strings.Split(line, "c9")[0]
			res = 0.0
		} else if strings.Contains(line, "1/2-1/2") {
			fen = strings.Split(line, "c9")[0]
			res = 0.5
		} else {
			continue
		}

		pos := ParseFEN(strings.TrimSpace(fen))
		samples = append(samples, TuneSample{Pos: pos, Result: res})
	}
	return samples, scanner.Err()
}

func sigmoid(eval float64, k float64) float64 {
	return 1.0 / (1.0 + math.Pow(10.0, -k*eval/400.0))
}

// ComputeMSE вычисляет среднеквадратичную ошибку оценки по всему датасету
func ComputeMSE(samples []TuneSample, k float64) float64 {
	if len(samples) == 0 {
		return 0
	}
	var totalErr float64
	for i := range samples {
		ev := float64(Evaluate(&samples[i].Pos))
		if samples[i].Pos.Side == Black {
			ev = -ev // Приводим к перспективе белых
		}
		pred := sigmoid(ev, k)
		diff := samples[i].Result - pred
		totalErr += diff * diff
	}
	return totalErr / float64(len(samples))
}

// FindOptimalK подбирает идеальный коэффициент масштабирования K (аналог NnueScale)
func FindOptimalK(samples []TuneSample) float64 {
	bestK := 1.0
	bestErr := ComputeMSE(samples, bestK)
	step := 0.2

	for iter := 0; iter < 15; iter++ {
		improved := false
		for _, cand := range []float64{bestK + step, bestK - step} {
			if cand <= 0.05 {
				continue
			}
			err := ComputeMSE(samples, cand)
			if err < bestErr {
				bestErr = err
				bestK = cand
				improved = true
			}
		}
		if !improved {
			step *= 0.5
		}
	}
	return bestK
}

// RunTexelTuning выполняет покоординатную оптимизацию ценностей фигур MG/EG
func RunTexelTuning(datasetPath string, epochs int) {
	start := time.Now()
	fmt.Printf("Loading dataset from %s...\n", datasetPath)
	samples, err := LoadEPDDataset(datasetPath, 200000)
	if err != nil {
		fmt.Printf("Failed to load dataset: %v\n", err)
		return
	}
	fmt.Printf("Loaded %d positions. Calibrating K...\n", len(samples))

	k := FindOptimalK(samples)
	bestMSE := ComputeMSE(samples, k)
	fmt.Printf("Initial K = %.4f | MSE = %.6f\n", k, bestMSE)

	for epoch := 1; epoch <= epochs; epoch++ {
		improved := false
		for p := Pawn; p <= Queen; p++ {
			for _, delta := range []int{2, -2} {
				mgValue[p] += delta
				mse := ComputeMSE(samples, k)
				if mse < bestMSE {
					bestMSE = mse
					improved = true
				} else {
					mgValue[p] -= delta
				}

				egValue[p] += delta
				mse = ComputeMSE(samples, k)
				if mse < bestMSE {
					bestMSE = mse
					improved = true
				} else {
					egValue[p] -= delta
				}
			}
		}
		fmt.Printf("Epoch %d/%d | MSE = %.6f | MG=%v | EG=%v\n", epoch, epochs, bestMSE, mgValue, egValue)
		if !improved {
			break
		}
	}

	fmt.Printf("Tuning finished in %v!\n", time.Since(start))
}
