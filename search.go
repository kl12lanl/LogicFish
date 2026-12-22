ackage main

import (
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"time"
)

const (
	MaxPly       = 128
	InfScore     = 30000
	MateScore    = 29000
	MateThreshold = 28000
)

// Флаги таблицы транспозиций
const (
	TTNone  uint8 = 0
	TTExact uint8 = 1
	TTAlpha uint8 = 2 // Upper bound
	TTBeta  uint8 = 3 // Lower bound
)

// TTEntry упакована в 16 байт для lockless доступа через два uint64
type TTEntry struct {
	Key  uint64
	Data uint64 // move(16) | score(16, int16) | depth(8) | flag(8) | age(8)
}

type TranspositionTable struct {
	entries []TTEntry
	mask    uint64
}

func NewTranspositionTable(mb int) *TranspositionTable {
	if mb < 1 {
		mb = 1
	}
	bytes := uint64(mb) * 1024 * 1024
	numEntries := bytes / 16
	// Округляем вниз до степени двойки для быстрой битовой маски
	size := uint64(1)
	for size*2 <= numEntries {
		size *= 2
	}
	return &TranspositionTable{
		entries: make([]TTEntry, size),
		mask:    size - 1,
	}
}

func (tt *TranspositionTable) Clear() {
	for i := range tt.entries {
		atomic.StoreUint64(&tt.entries[i].Key, 0)
		atomic.StoreUint64(&tt.entries[i].Data, 0)
	}
}

func packTTData(m Move, score int, depth int, flag uint8) uint64 {
	return uint64(m) |
		(uint64(uint16(int16(score))) << 16) |
		(uint64(uint8(depth)) << 32) |
		(uint64(flag) << 40)
}

func unpackTTData(data uint64) (m Move, score int, depth int, flag uint8) {
	m = Move(data & 0xFFFF)
	score = int(int16((data >> 16) & 0xFFFF))
	depth = int((data >> 32) & 0xFF)
	flag = uint8((data >> 40) & 0xFF)
	return
}

func (tt *TranspositionTable) Store(hash uint64, m Move, score int, depth int, flag uint8, ply int) {
	// Корректируем оценку мата относительно корня перед записью
	if score > MateThreshold {
		score += ply
	} else if score < -MateThreshold {
		score -= ply
	}

	idx := hash & tt.mask
	data := packTTData(m, score, depth, flag)
	// Lockless XOR-проверка целостности
	atomic.StoreUint64(&tt.entries[idx].Data, data)
	atomic.StoreUint64(&tt.entries[idx].Key, hash^data)
}

func (tt *TranspositionTable) Probe(hash uint64, ply int) (m Move, score int, depth int, flag uint8, hit bool) {
	idx := hash & tt.mask
	key := atomic.LoadUint64(&tt.entries[idx].Key)
	data := atomic.LoadUint64(&tt.entries[idx].Data)

	if (key ^ data) != hash {
		return NullMove, 0, 0, TTNone, false
	}

	m, score, depth, flag = unpackTTData(data)
	if score > MateThreshold {
		score -= ply
	} else if score < -MateThreshold {
		score += ply
	}
	return m, score, depth, flag, true
}

// Таблица редукций LMR (инициализируется один раз)
var lmrTable [64][64]int

func initLMR() {
	for d := 1; d < 64; d++ {
		for m := 1; m < 64; m++ {
			lmrTable[d][m] = int(0.75 + math.Log(float64(d))*math.Log(float64(m))/2.25)
		}
	}
}

type SearchLimits struct {
	MaxDepth  int
	SoftLimit time.Duration
	HardLimit time.Duration
}

type Searcher struct {
	TT      *TranspositionTable
	Threads int
	stop    atomic.Bool
	nodes   atomic.Uint64
	start   time.Time
	limits  SearchLimits
}

func NewSearcher(tt *TranspositionTable) *Searcher {
	return &Searcher{
		TT:      tt,
		Threads: 1,
	}
}

func (s *Searcher) Stop() {
	s.stop.Store(true)
}

type SearchWorker struct {
	id       int
	searcher *Searcher
	pos      Position
	killers  [MaxPly][2]Move
	history  [2][64][64]int
	pvTable  [MaxPly][MaxPly]Move
	pvLength [MaxPly]int
	localNodes uint64
}

func (s *Searcher) Think(rootPos *Position, limits SearchLimits) Move {
	s.stop.Store(false)
	s.nodes.Store(0)
	s.start = time.Now()
	s.limits = limits
	if limits.MaxDepth <= 0 {
		s.limits.MaxDepth = 64
	}

	threads := s.Threads
	if threads < 1 {
		threads = 1
	}

	var wg sync.WaitGroup
	var bestMove atomic.Uint32

	// Запускаем вспомогательные потоки Lazy SMP (id = 1..Threads-1)
	for t := 1; t < threads; t++ {
		wg.Add(1)
		go func(tid int) {
			defer wg.Done()
			w := &SearchWorker{
				id:       tid,
				searcher: s,
				pos:      *rootPos,
			}
			w.iterativeDeepening(false)
		}(t)
	}

	// Главный поток (id = 0) управляет временем и выводит UCI info
	mainWorker := &SearchWorker{
		id:       0,
		searcher: s,
		pos:      *rootPos,
	}
	bm := mainWorker.iterativeDeepening(true)
	bestMove.Store(uint32(bm))

	// Останавливаем все вспомогательные потоки
	s.stop.Store(true)
	wg.Wait()

	return Move(bestMove.Load())
}

func (w *SearchWorker) checkTime() bool {
	if w.searcher.stop.Load() {
		return true
	}
	w.localNodes++
	if (w.localNodes & 2047) == 0 {
		w.searcher.nodes.Add(2048)
		if w.id == 0 && w.searcher.limits.HardLimit > 0 {
			if time.Since(w.searcher.start) >= w.searcher.limits.HardLimit {
				w.searcher.stop.Store(true)
				return true
			}
		}
	}
	return false
}

func (w *SearchWorker) iterativeDeepening(isMain bool) Move {
	bestMove := NullMove
	score := 0

	for depth := 1; depth <= w.searcher.limits.MaxDepth; depth++ {
		// Вспомогательные потоки slightly варьируют глубину для диверсификации дерева Lazy SMP
		searchDepth := depth
		if !isMain && (w.id%2 == 1) && depth > 1 {
			searchDepth = depth + 1
		}

		// Aspiration Windows на глубинах >= 4
		alpha, beta := -InfScore, InfScore
		delta := 25
		if searchDepth >= 4 {
			alpha = max(-InfScore, score-delta)
			beta = min(InfScore, score+delta)
		}

		for {
			val := w.alphaBeta(searchDepth, alpha, beta, 0, true)
			if w.searcher.stop.Load() {
				break
			}
			if val <= alpha {
				beta = (alpha + beta) / 2
				alpha = max(-InfScore, val-delta)
				delta *= 2
			} else if val >= beta {
				beta = min(InfScore, val+delta)
				delta *= 2
			} else {
				score = val
				break
			}
		}

		if w.searcher.stop.Load() {
			break
		}

		if w.pvLength[0] > 0 {
			bestMove = w.pvTable[0][0]
		}

		if isMain {
			elapsed := time.Since(w.searcher.start)
			totalNodes := w.searcher.nodes.Load() + (w.localNodes & 2047)
			nps := uint64(0)
			if elapsed.Seconds() > 0 {
				nps = uint64(float64(totalNodes) / elapsed.Seconds())
			}

			scoreStr := fmt.Sprintf("cp %d", score)
			if score > MateThreshold {
				mateIn := (MateScore - score + 1) / 2
				scoreStr = fmt.Sprintf("mate %d", mateIn)
			} else if score < -MateThreshold {
				mateIn := -(MateScore + score + 1) / 2
				scoreStr = fmt.Sprintf("mate %d", mateIn)
			}

			pvStr := ""
			for i := 0; i < w.pvLength[0]; i++ {
				pvStr += " " + w.pvTable[0][i].String()
			}

			fmt.Printf("info depth %d score %s nodes %d nps %d time %d pv%s\n",
				depth, scoreStr, totalNodes, nps, elapsed.Milliseconds(), pvStr)

			// Проверка мягкого лимита времени после завершения итерации
			if w.searcher.limits.SoftLimit > 0 && elapsed >= w.searcher.limits.SoftLimit {
				w.searcher.stop.Store(true)
				break
			}
		}
	}

	return bestMove
}

func (w *SearchWorker) alphaBeta(depth, alpha, beta, ply int, doNull bool) int {
	w.pvLength[ply] = 0

	if w.checkTime() {
		return 0
	}

	if ply >= MaxPly-1 {
		return Evaluate(&w.pos)
	}

	isRoot := ply == 0
	isPV := (beta - alpha) > 1

	// Проверка на ничью (правило 50 ходов и повторения)
	if !isRoot {
		if w.pos.HalfMove >= 100 || w.pos.IsRepetition() {
			return 0
		}
	}

	inCheck := w.pos.InCheck(w.pos.Side)
	if inCheck {
		depth++ // Продление при шахе (Check Extension)
	}

	if depth <= 0 {
		return w.quiescence(alpha, beta, ply)
	}

	// Обращение к таблице транспозиций (TT)
	origAlpha := alpha
	ttMove, ttScore, ttDepth, ttFlag, ttHit := w.searcher.TT.Probe(w.pos.Hash, ply)
	if ttHit && !isRoot && !isPV && ttDepth >= depth {
		if ttFlag == TTExact ||
			(ttFlag == TTBeta && ttScore >= beta) ||
			(ttFlag == TTAlpha && ttScore <= alpha) {
			return ttScore
		}
	}

	staticEval := Evaluate(&w.pos)

	// Reverse Futility Pruning (RFP)
	if !isPV && !inCheck && depth <= 6 && staticEval-80*depth >= beta {
		return staticEval
	}

	// Null Move Pruning (NMP)
	if doNull && !isPV && !inCheck && depth >= 3 && staticEval >= beta && w.pos.HasNonPawnMaterial(w.pos.Side) {
		R := 3 + depth/6
		w.pos.MakeNullMove()
		nullScore := -w.alphaBeta(depth-1-R, -beta, -beta+1, ply+1, false)
		w.pos.UnmakeNullMove()

		if w.searcher.stop.Load() {
			return 0
		}
		if nullScore >= beta {
			if nullScore > MateThreshold {
				return beta
			}
			return nullScore
		}
	}

	// Генерация и сортировка ходов на стеке (без аллокаций!)
	var moves [256]Move
	var scores [256]int
	count := w.pos.GenerateMoves(&moves)
	w.scoreMoves(&moves, &scores, count, ttMove, ply)

	bestScore := -InfScore
	bestMove := NullMove
	legalMoves := 0

	for i := 0; i < count; i++ {
		mv := pickBestMove(&moves, &scores, i, count)

		w.pos.MakeMove(mv)
		if w.pos.InCheck(w.pos.Side ^ 1) {
			w.pos.UnmakeMove(mv)
			continue
		}
		legalMoves++

		var score int
		if legalMoves == 1 {
			score = -w.alphaBeta(depth-1, -beta, -alpha, ply+1, true)
		} else {
			// Late Move Reductions (LMR)
			reduction := 0
			if depth >= 3 && legalMoves > 3 && !inCheck && !mv.IsCapture() && !mv.IsPromotion() {
				dIdx := min(depth, 63)
				mIdx := min(legalMoves, 63)
				reduction = lmrTable[dIdx][mIdx]
				if isPV {
					reduction--
				}
				if reduction < 0 {
					reduction = 0
				}
				if depth-1-reduction < 1 {
					reduction = depth - 2
				}
			}

			// Поиск с нулевым окном (PVS)
			score = -w.alphaBeta(depth-1-reduction, -alpha-1, -alpha, ply+1, true)
			if score > alpha && reduction > 0 {
				score = -w.alphaBeta(depth-1, -alpha-1, -alpha, ply+1, true)
			}
			if score > alpha && score < beta {
				score = -w.alphaBeta(depth-1, -beta, -alpha, ply+1, true)
			}
		}

		w.pos.UnmakeMove(mv)

		if w.searcher.stop.Load() {
			return 0
		}

		if score > bestScore {
			bestScore = score
			bestMove = mv

			if score > alpha {
				alpha = score

				// Обновляем Principal Variation
				w.pvTable[ply][0] = mv
				copy(w.pvTable[ply][1:], w.pvTable[ply+1][:w.pvLength[ply+1]])
				w.pvLength[ply] = w.pvLength[ply+1] + 1

				if alpha >= beta {
					// Сохраняем Killer и History для тихих ходов
					if !mv.IsCapture() && !mv.IsPromotion() {
						if w.killers[ply][0] != mv {
							w.killers[ply][1] = w.killers[ply][0]
w.killers[ply][0] = mv
}
bonus := depth * depth
w.history[w.pos.Side][mv.From()][mv.To()] += bonus
if w.history[w.pos.Side][mv.From()][mv.To()] > 16384 {
w.ageHistory()
}
}
break
}
}
}
}
if legalMoves == 0 {
if inCheck {
return -MateScore + ply
}
return 0 // Пат
}
ttFlagToStore := TTExact
if bestScore <= origAlpha {
ttFlagToStore = TTAlpha
} else if bestScore >= beta {
ttFlagToStore = TTBeta
}
w.searcher.TT.Store(w.pos.Hash, bestMove, bestScore, depth, ttFlagToStore, ply)
return bestScore
}
func (w *SearchWorker) quiescence(alpha, beta, ply int) int {
if w.checkTime() {
return 0
}
if ply >= MaxPly-1 {
return Evaluate(&w.pos)
}
standPat := Evaluate(&w.pos)
if standPat >= beta {
return beta
}
if standPat > alpha {
alpha = standPat
}
var moves [256]Move
var scores [256]int
count := w.pos.GenerateCaptures(&moves)
w.scoreMoves(&moves, &scores, count, NullMove, ply)
for i := 0; i < count; i++ {
mv := pickBestMove(&moves, &scores, i, count)
w.pos.MakeMove(mv)
if w.pos.InCheck(w.pos.Side ^ 1) {
w.pos.UnmakeMove(mv)
continue
}
score := -w.quiescence(-beta, -alpha, ply+1)
w.pos.UnmakeMove(mv)
if w.searcher.stop.Load() {
return 0
}
if score >= beta {
return beta
}
if score > alpha {
alpha = score
}
}
return alpha
}
var mvvLva = [6][6]int{
{105, 205, 305, 405, 505, 605}, // Жертва: Пешка
{104, 204, 304, 404, 504, 604}, // Жертва: Конь
{103, 203, 303, 403, 503, 603}, // Жертва: Слон
{102, 202, 302, 402, 502, 602}, // Жертва: Ладья
{101, 201, 301, 401, 501, 601}, // Жертва: Ферзь
{100, 200, 300, 400, 500, 600}, // Жертва: Король
}
func (w *SearchWorker) scoreMoves(moves *[256]Move, scores *[256]int, count int, ttMove Move, ply int) {
for i := 0; i < count; i++ {
mv := moves[i]
if mv == ttMove {
scores[i] = 1_000_000
} else if mv.IsCapture() {
attacker := w.pos.Mailbox[mv.From()] % 6
victim := Pawn
if !mv.IsEP() {
victim = w.pos.Mailbox[mv.To()] % 6
}
scores[i] = 100_000 + mvvLva[attacker][victim]
} else if mv.IsPromotion() {
scores[i] = 90_000 + mv.PromoPiece()*100
} else if mv == w.killers[ply][0] {
scores[i] = 80_000
} else if mv == w.killers[ply][1] {
scores[i] = 70_000
} else {
scores[i] = w.history[w.pos.Side][mv.From()][mv.To()]
}
}
}
func pickBestMove(moves *[256]Move, scores *[256]int, start, count int) Move {
bestIdx := start
bestScore := scores[start]
for j := start + 1; j < count; j++ {
if scores[j] > bestScore {
bestScore = scores[j]
bestIdx = j
}
}
moves[start], moves[bestIdx] = moves[bestIdx], moves[start]
scores[start], scores[bestIdx] = scores[bestIdx], scores[start]
return moves[start]
}
func (w *SearchWorker) ageHistory() {
for c := 0; c < 2; c++ {
for f := 0; f < 64; f++ {
for t := 0; t < 64; t++ {
w.history[c][f][t] /= 2
}
}
}
}
