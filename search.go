package main

import (
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

const (
	MaxPly        = 128
	InfScore      = 30000
	MateScore     = 29000
	MateThreshold = 28000

	TTNone  uint8 = 0
	TTExact uint8 = 1
	TTAlpha uint8 = 2
	TTBeta  uint8 = 3
)

type TTEntry struct {
	Key  uint64
	Data uint64
}

type TranspositionTable struct {
	entries []TTEntry
	mask    uint64
}

func NewTranspositionTable(mb int) *TranspositionTable {
	if mb < 1 {
		mb = 1
	}
	numEntries := (uint64(mb) * 1024 * 1024) / 16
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

func (tt *TranspositionTable) Store(hash uint64, m Move, score int, depth int, flag uint8, ply int) {
	if score > MateThreshold {
		score += ply
	} else if score < -MateThreshold {
		score -= ply
	}
	idx := hash & tt.mask
	data := uint64(m) | (uint64(uint16(int16(score))) << 16) | (uint64(uint8(depth)) << 32) | (uint64(flag) << 40)
	atomic.StoreUint64(&tt.entries[idx].Data, data)
	atomic.StoreUint64(&tt.entries[idx].Key, hash^data)
}

func (tt *TranspositionTable) Probe(hash uint64, ply int) (Move, int, int, uint8, bool) {
	idx := hash & tt.mask
	key := atomic.LoadUint64(&tt.entries[idx].Key)
	data := atomic.LoadUint64(&tt.entries[idx].Data)
	if (key ^ data) != hash {
		return NullMove, 0, 0, TTNone, false
	}
	m := Move(data & 0xFFFF)
	score := int(int16((data >> 16) & 0xFFFF))
	depth := int((data >> 32) & 0xFF)
	flag := uint8((data >> 40) & 0xFF)
	if score > MateThreshold {
		score -= ply
	} else if score < -MateThreshold {
		score += ply
	}
	return m, score, depth, flag, true
}

// ============================================================================
// STATIC EXCHANGE EVALUATION (SEE) — Оценка выгодности размена на клетке
// ============================================================================

var seePieceValues = [7]int{100, 320, 330, 500, 950, 20000, 0}

func (pos *Position) SEE(m Move) int {
	from, to := m.From(), m.To()
	attacker := pos.Mailbox[from] % 6
	victim := None
	if m.IsEP() {
		victim = Pawn
	} else if m.IsCapture() {
		victim = pos.Mailbox[to] % 6
	}
	if m.IsPromotion() {
		attacker = m.PromoPiece()
	}

	var gain [32]int
	d := 0
	gain[d] = seePieceValues[victim]
	if m.IsPromotion() {
		gain[d] += seePieceValues[attacker] - seePieceValues[Pawn]
	}

	occ := pos.Occupied() ^ (uint64(1) << from)
	if m.IsEP() {
		capSq := to - 8
		if pos.Side == Black {
			capSq = to + 8
		}
		occ ^= (uint64(1) << capSq)
	}

	side := pos.Side ^ 1
	lastVal := seePieceValues[attacker]

	for {
		d++
		gain[d] = lastVal - gain[d-1]
		if max(-gain[d-1], gain[d]) < 0 {
			break
		}

		// Ищем наименьшую по ценности фигуру стороны `side`, атакующую `to`
		attSq, attType := pos.smallestAttacker(to, side, occ)
		if attSq == -1 {
			break
		}
		occ ^= (uint64(1) << attSq)
		lastVal = seePieceValues[attType]
		side ^= 1
	}

	for d--; d > 0; d-- {
		gain[d-1] = -max(-gain[d-1], gain[d])
	}
	return gain[0]
}

func (pos *Position) smallestAttacker(sq, side int, occ uint64) (int, int) {
	// 1. Пешки
	pawns := pawnAttacks[side^1][sq] & pos.PiecesBB(side, Pawn) & occ
	if pawns != 0 {
		return trailingZeros(pawns), Pawn
	}
	// 2. Кони
	knights := knightAttacks[sq] & pos.PiecesBB(side, Knight) & occ
	if knights != 0 {
		return trailingZeros(knights), Knight
	}
	// 3. Слоны
	diag := bishopAttacks(sq, occ) & occ
	bishops := diag & pos.PiecesBB(side, Bishop)
	if bishops != 0 {
		return trailingZeros(bishops), Bishop
	}
	// 4. Ладьи
	ortho := rookAttacks(sq, occ) & occ
	rooks := ortho & pos.PiecesBB(side, Rook)
	if rooks != 0 {
		return trailingZeros(rooks), Rook
	}
	// 5. Ферзи
	queens := (diag | ortho) & pos.PiecesBB(side, Queen)
	if queens != 0 {
		return trailingZeros(queens), Queen
	}
	// 6. Король
	king := kingAttacks[sq] & pos.PiecesBB(side, King) & occ
	if king != 0 {
		return trailingZeros(king), King
	}
	return -1, None
}

func trailingZeros(x uint64) int {
	n := 0
	for (x & 1) == 0 {
		x >>= 1
		n++
	}
	return n
}

// ============================================================================
// ПОИСК С PVS, SINGULAR EXTENSIONS, RAZORING, FUTILITY, LMP И LAZY SMP
// ============================================================================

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
	return &Searcher{TT: tt, Threads: 1}
}

func (s *Searcher) Stop() { s.stop.Store(true) }

type SearchWorker struct {
	id           int
	searcher     *Searcher
	pos          Position
	killers      [MaxPly][2]Move
	counterMoves [64][64]Move
	history      [2][64][64]int
	evalStack    [MaxPly]int
	moveStack    [MaxPly]Move
	pvTable      [MaxPly][MaxPly]Move
	pvLength     [MaxPly]int
	localNodes   uint64
}

func (s *Searcher) Think(rootPos *Position, limits SearchLimits) Move {
	// 1. Проверяем 7-фигурную эндшпильную базу Syzygy в корне
	if tbMove, tbScore, ok := rootPos.ProbeSyzygyRoot(); ok {
		fmt.Printf("info depth 1 score cp %d nodes 1 pv %s\n", tbScore, tbMove.String())
		return tbMove
	}

	// 2. Проверяем дебютную книгу Polyglot
	if bookMove := rootPos.ProbeBook(); bookMove != NullMove {
		fmt.Printf("info string book move %s\n", bookMove.String())
		return bookMove
	}

	s.stop.Store(false)
	s.nodes.Store(0)
	s.start = time.Now()
	s.limits = limits
	if limits.MaxDepth <= 0 {
		s.limits.MaxDepth = 64
	}

	threads := max(1, s.Threads)
	var wg sync.WaitGroup

	for t := 1; t < threads; t++ {
		wg.Add(1)
		go func(tid int) {
			defer wg.Done()
			w := &SearchWorker{id: tid, searcher: s, pos: *rootPos}
			w.iterativeDeepening(false)
		}(t)
	}

	mainW := &SearchWorker{id: 0, searcher: s, pos: *rootPos}
	bm := mainW.iterativeDeepening(true)

	s.stop.Store(true)
	wg.Wait()
	return bm
}

func (w *SearchWorker) checkTime() bool {
	if w.searcher.stop.Load() {
		return true
	}
	w.localNodes++
	if (w.localNodes & 2047) == 0 {
		w.searcher.nodes.Add(2048)
		if w.id == 0 && w.searcher.limits.HardLimit > 0 && time.Since(w.searcher.start) >= w.searcher.limits.HardLimit {
			w.searcher.stop.Store(true)
			return true
		}
	}
	return false
}

func (w *SearchWorker) iterativeDeepening(isMain bool) Move {
	bestMove := NullMove
	score := 0

	for depth := 1; depth <= w.searcher.limits.MaxDepth; depth++ {
		searchDepth := depth
		if !isMain && (w.id%2 == 1) && depth > 1 {
			searchDepth = depth + 1
		}

		alpha, beta := -InfScore, InfScore
		delta := 20
		if searchDepth >= 4 {
			alpha = max(-InfScore, score-delta)
			beta = min(InfScore, score+delta)
		}

		for {
			val := w.alphaBeta(searchDepth, alpha, beta, 0, true, NullMove)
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
				scoreStr = fmt.Sprintf("mate %d", (MateScore-score+1)/2)
			} else if score < -MateThreshold {
				scoreStr = fmt.Sprintf("mate %d", -(MateScore+score+1)/2)
			}

			pvStr := ""
			for i := 0; i < w.pvLength[0]; i++ {
				pvStr += " " + w.pvTable[0][i].String()
			}
			fmt.Printf("info depth %d score %s nodes %d nps %d time %d pv%s\n",
				depth, scoreStr, totalNodes, nps, elapsed.Milliseconds(), pvStr)

			if w.searcher.limits.SoftLimit > 0 && elapsed >= w.searcher.limits.SoftLimit {
				w.searcher.stop.Store(true)
				break
			}
		}
	}
	return bestMove
}

func (w *SearchWorker) alphaBeta(depth, alpha, beta, ply int, doNull bool, excludedMove Move) int {
	w.pvLength[ply] = 0
	if w.checkTime() {
		return 0
	}
	if ply >= MaxPly-1 {
		return Evaluate(&w.pos)
	}

	isRoot := ply == 0
	isPV := (beta - alpha) > 1

	if !isRoot && (w.pos.HalfMove >= 100 || w.pos.IsRepetition()) {
		return 0
	}

	inCheck := w.pos.InCheck(w.pos.Side)
	if inCheck {
		depth++
	}
	if depth <= 0 {
		return w.quiescence(alpha, beta, ply)
	}

	origAlpha := alpha
	ttMove, ttScore, ttDepth, ttFlag, ttHit := w.searcher.TT.Probe(w.pos.Hash, ply)
	if excludedMove == NullMove && ttHit && !isRoot && !isPV && ttDepth >= depth {
		if ttFlag == TTExact || (ttFlag == TTBeta && ttScore >= beta) || (ttFlag == TTAlpha && ttScore <= alpha) {
			return ttScore
		}
	}

	staticEval := Evaluate(&w.pos)
	w.evalStack[ply] = staticEval
	improving := ply >= 2 && staticEval > w.evalStack[ply-2]

	// 1. Razoring (на глубинах 1..2 если позиция сильно ниже alpha)
	if !isPV && !inCheck && excludedMove == NullMove && depth <= 2 && staticEval+300*depth <= alpha {
		qScore := w.quiescence(alpha, beta, ply)
		if qScore <= alpha {
			return qScore
		}
	}

	// 2. Reverse Futility Pruning (Static Null Move Pruning)
	if !isPV && !inCheck && excludedMove == NullMove && depth <= 7 {
		margin := 75 * depth
		if improving {
			margin -= 20 * depth
		}
		if staticEval-margin >= beta {
			return staticEval
		}
	}

	// 3. Null Move Pruning (NMP)
	if doNull && !isPV && !inCheck && excludedMove == NullMove && depth >= 3 && staticEval >= beta && w.pos.HasNonPawnMaterial(w.pos.Side) {
		R := 3 + depth/5 + min(3, (staticEval-beta)/200)
		w.pos.MakeNullMove()
		w.moveStack[ply] = NullMove
		nullScore := -w.alphaBeta(depth-1-R, -beta, -beta+1, ply+1, false, NullMove)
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
var moves [256]Move
var scores [256]int
count := w.pos.GenerateMoves(&moves)
w.scoreMoves(&moves, &scores, count, ttMove, ply)
bestScore := -InfScore
bestMove := NullMove
legalMoves := 0
quietMovesPlayed := 0
for i := 0; i < count; i++ {
mv := pickBestMove(&moves, &scores, i, count)
if mv == excludedMove {
continue
}
isQuiet := !mv.IsCapture() && !mv.IsPromotion()
// 4. Late Move Pruning (LMP) & Futility Pruning для тихих ходов на малых глубинах
if !isRoot && !isPV && !inCheck && isQuiet && bestScore > -MateThreshold {
if depth <= 4 && quietMovesPlayed >= (4+depthdepth) {
continue
}
if depth <= 5 && staticEval+110depth <= alpha {
continue
}
}
// 5. SEE Pruning для плохих взятий на малых глубинах
if !isRoot && !isPV && !inCheck && mv.IsCapture() && depth <= 4 && bestScore > -MateThreshold {
if w.pos.SEE(mv) < -90*depth {
continue
}
}
// 6. Singular Extensions (продлеваем явно сильнейший ход из TT)
extension := 0
if !isRoot && depth >= 7 && mv == ttMove && excludedMove == NullMove &&
ttHit && ttDepth >= depth-3 && (ttFlag == TTBeta || ttFlag == TTExact) &&
ttScore > -MateThreshold && ttScore < MateThreshold {
sBeta := ttScore - 2*depth
sScore := w.alphaBeta((depth-1)/2, sBeta-1, sBeta, ply, false, mv)
if sScore < sBeta {
extension = 1
}
}
w.pos.MakeMove(mv)
if w.pos.InCheck(w.pos.Side ^ 1) {
w.pos.UnmakeMove(mv)
continue
}
w.moveStack[ply] = mv
legalMoves++
if isQuiet {
quietMovesPlayed++
}
newDepth := depth - 1 + extension
var score int
if legalMoves == 1 {
score = -w.alphaBeta(newDepth, -beta, -alpha, ply+1, true, NullMove)
} else {
reduction := 0
if depth >= 3 && legalMoves > 3 && !inCheck && isQuiet {
reduction = lmrTable[min(depth, 63)][min(legalMoves, 63)]
if isPV {
reduction--
}
if !improving {
reduction++
}
if reduction < 0 {
reduction = 0
}
if newDepth-reduction < 1 {
reduction = max(0, newDepth-1)
}
}
score = -w.alphaBeta(newDepth-reduction, -alpha-1, -alpha, ply+1, true, NullMove)
if score > alpha && reduction > 0 {
score = -w.alphaBeta(newDepth, -alpha-1, -alpha, ply+1, true, NullMove)
}
if score > alpha && score < beta {
score = -w.alphaBeta(newDepth, -beta, -alpha, ply+1, true, NullMove)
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
w.pvTable[ply][0] = mv
copy(w.pvTable[ply][1:], w.pvTable[ply+1][:w.pvLength[ply+1]])
w.pvLength[ply] = w.pvLength[ply+1] + 1
if alpha >= beta {
if isQuiet {
if w.killers[ply][0] != mv {
w.killers[ply][1] = w.killers[ply][0]
w.killers[ply][0] = mv
}
if ply > 0 && w.moveStack[ply-1] != NullMove {
prev := w.moveStack[ply-1]
w.counterMoves[prev.From()][prev.To()] = mv
}
w.history[w.pos.Side][mv.From()][mv.To()] += depth * depth
if w.history[w.pos.Side][mv.From()][mv.To()] > 16384 {
for c := 0; c < 2; c++ {
for f := 0; f < 64; f++ {
for t := 0; t < 64; t++ {
w.history[c][f][t] /= 2
}
}
}
}
}
break
}
}
}
}
if legalMoves == 0 {
if excludedMove != NullMove {
return alpha
}
if inCheck {
return -MateScore + ply
}
return 0
}
if excludedMove == NullMove {
ttFlagToStore := TTExact
if bestScore <= origAlpha {
ttFlagToStore = TTAlpha
} else if bestScore >= beta {
ttFlagToStore = TTBeta
}
w.searcher.TT.Store(w.pos.Hash, bestMove, bestScore, depth, ttFlagToStore, ply)
}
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
// Отсекаем заведомо проигрывающие взятия в QSearch (SEE < 0)
if !mv.IsPromotion() && w.pos.SEE(mv) < 0 {
continue
}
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
{105, 205, 305, 405, 505, 605},
{104, 204, 304, 404, 504, 604},
{103, 203, 303, 403, 503, 603},
{102, 202, 302, 402, 502, 602},
{101, 201, 301, 401, 501, 601},
{100, 200, 300, 400, 500, 600},
}
func (w *SearchWorker) scoreMoves(moves *[256]Move, scores *[256]int, count int, ttMove Move, ply int) {
var cm Move
if ply > 0 && w.moveStack[ply-1] != NullMove {
prev := w.moveStack[ply-1]
cm = w.counterMoves[prev.From()][prev.To()]
}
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
seeBonus := 100_000
if w.pos.SEE(mv) < 0 {
seeBonus = 10_000 // Плохие взятия опускаем ниже киллеров
}
scores[i] = seeBonus + mvvLva[attacker][victim]
} else if mv.IsPromotion() {
scores[i] = 90_000 + mv.PromoPiece()*100
} else if mv == w.killers[ply][0] {
scores[i] = 80_000
} else if mv == w.killers[ply][1] {
scores[i] = 70_000
} else if mv == cm {
scores[i] = 65_000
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
