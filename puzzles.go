package main

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	LearnedBookPath = "learned_puzzles.bin"
	SolvedEPDPath   = "solved_puzzles.epd"
	MaxRetryAttempts = 4 // Максимум попыток на одну сложную позицию
)

type LichessPuzzleResponse struct {
	Game struct {
		PGN string `json:"pgn"`
	} `json:"game"`
	Puzzle struct {
		ID         string   `json:"id"`
		Rating     int      `json:"rating"`
		Plays      int      `json:"plays"`
		InitialPly int      `json:"initialPly"`
		Solution   []string `json:"solution"`
		Themes     []string `json:"themes"`
	} `json:"puzzle"`
}

type TacticalTask struct {
	ID       string
	FEN      string
	Rating   int
	Solution []string
}

// solvePositionWithRetries заставляет движок решать позицию повторно с ростом времени, пока он не найдёт правильный ход
func solvePositionWithRetries(searcher *Searcher, tt *TranspositionTable, pos *Position, expectedMove Move, baseThinkMs int) (bool, int) {
	multipliers := []int{1, 3, 8, 20} // Рост времени: 1x -> 3x -> 8x -> 20x

	for attempt := 0; attempt < MaxRetryAttempts; attempt++ {
		thinkMs := baseThinkMs * multipliers[attempt]
		maxDepth := 18 + attempt*4

		// На первой попытке используем накопленный TT, на повторных — чистим или углубляем поиск
		if attempt > 0 {
			tt.Clear()
		}

		engineMove := searcher.Think(pos, SearchLimits{
			MaxDepth:  maxDepth,
			SoftLimit: time.Duration(thinkMs) * time.Millisecond,
			HardLimit: time.Duration(thinkMs*2) * time.Millisecond,
		})

		if engineMove == expectedMove {
			return true, attempt + 1
		}
	}

	return false, MaxRetryAttempts
}

func FetchLichessDailyPuzzle() (*LichessPuzzleResponse, error) {
	client := &http.Client{Timeout: 8 * time.Second}
	req, err := http.NewRequest("GET", "https://lichess.org", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("lichess API status: %d", resp.StatusCode)
	}

	var p LichessPuzzleResponse
	if err := json.NewDecoder(resp.Body).Decode(&p); err != nil {
		return nil, err
	}
	return &p, nil
}

func FetchLichessPuzzles(count int) []TacticalTask {
	var tasks []TacticalTask
	client := &http.Client{Timeout: 10 * time.Second}

	if daily, err := FetchLichessDailyPuzzle(); err == nil && len(daily.Puzzle.Solution) > 0 {
		if fen := pgnToFENAtPly(daily.Game.PGN, daily.Puzzle.InitialPly); fen != "" {
			tasks = append(tasks, TacticalTask{
				ID:       daily.Puzzle.ID,
				FEN:      fen,
				Rating:   daily.Puzzle.Rating,
				Solution: daily.Puzzle.Solution,
			})
		}
	}

	for len(tasks) < count {
		req, err := http.NewRequest("GET", "https://lichess.org", nil)
		if err != nil {
			break
		}
		req.Header.Set("Accept", "application/json")
		resp, err := client.Do(req)
		if err != nil || resp.StatusCode != http.StatusOK {
			if resp != nil {
				resp.Body.Close()
			}
			break
		}
		var p LichessPuzzleResponse
		err = json.NewDecoder(resp.Body).Decode(&p)
		resp.Body.Close()
		if err != nil || len(p.Puzzle.Solution) == 0 {
			break
		}
		if fen := pgnToFENAtPly(p.Game.PGN, p.Puzzle.InitialPly); fen != "" {
			tasks = append(tasks, TacticalTask{
				ID:       p.Puzzle.ID,
				FEN:      fen,
				Rating:   p.Puzzle.Rating,
				Solution: p.Puzzle.Solution,
			})
		}
		time.Sleep(150 * time.Millisecond)
	}

	builtin := []TacticalTask{
		{ID: "tac_01", FEN: "r1bqkb1r/pppp1ppp/2n2n2/4p2Q/2B1P3/8/PPPP1PPP/RNB1K1NR w KQkq - 4 4", Rating: 1550, Solution: []string{"h5f7"}},
		{ID: "tac_02", FEN: "r1b1k2r/ppppqppp/2n2n2/4p3/1bB1P3/2N2N2/PPPP1PPP/R1BQ1RK1 w kq - 6 6", Rating: 1850, Solution: []string{"c3d5", "f6d5", "e4d5"}},
		{ID: "tac_03", FEN: "2rr3k/pp3pp1/1nnqbN1p/3pN3/2pP4/2P3Q1/PPB2PPP/R4RK1 w - - 0 1", Rating: 2350, Solution: []string{"g3g6", "f7g6", "e5g6"}},
		{ID: "tac_04", FEN: "r2q1rk1/ppp2ppp/2n1bn2/2b1p3/4P3/2NP1N2/PPP1BPPP/R1BQ1RK1 b - - 0 7", Rating: 1700, Solution: []string{"f6g4"}},
		{ID: "tac_05", FEN: "6k1/5ppp/8/8/8/8/5PPP/3R2K1 w - - 0 1", Rating: 1500, Solution: []string{"d1d8"}},
		{ID: "tac_06", FEN: "r4rk1/1pp1qppp/p1np1n2/2b1p1B1/2B1P1b1/P1NP1N2/1PP1QPPP/R4RK1 w - - 0 10", Rating: 2150, Solution: []string{"c3d5", "f6d5", "g5d8"}},
	}
	for _, b := range builtin {
		if len(tasks) >= count {
			break
		}
		tasks = append(tasks, b)
	}

	return tasks
}

func pgnToFENAtPly(pgn string, initialPly int) string {
	pos := NewStartPos()
	tokens := strings.Fields(pgn)
	ply := 0
	for _, tok := range tokens {
		if strings.HasSuffix(tok, ".") || tok == "1-0" || tok == "0-1" || tok == "1/2-1/2" || tok == "*" {
			continue
		}
		mv := pos.ParseSANMove(tok)
		if mv == NullMove {
			return ""
		}
		pos.MakeMove(mv)
		ply++
		if ply > initialPly {
			break
		}
	}
	return pos.ToFEN()
}

func (pos *Position) ParseSANMove(san string) Move {
	clean := strings.TrimRight(san, "+#!?")
	var moves [256]Move
	cnt := pos.GenerateMoves(&moves)

	if clean == "O-O" || clean == "0-0" {
		for i := 0; i < cnt; i++ {
			if moves[i].Flags() == FlagKingCastle {
				return moves[i]
			}
		}
		return NullMove
	}
	if clean == "O-O-O" || clean == "0-0-0" {
		for i := 0; i < cnt; i++ {
			if moves[i].Flags() == FlagQueenCastle {
				return moves[i]
			}
		}
		return NullMove
	}

	promoPiece := None
	if eqIdx := strings.IndexByte(clean, '='); eqIdx != -1 && eqIdx+1 < len(clean) {
		switch clean[eqIdx+1] {
		case 'N':
			promoPiece = Knight
		case 'B':
			promoPiece = Bishop
		case 'R':
			promoPiece = Rook
		case 'Q':
			promoPiece = Queen
		}
		clean = clean[:eqIdx]
	}

	if len(clean) < 2 {
		return NullMove
	}
	toFile := int(clean[len(clean)-2] - 'a')
	toRank := int(clean[len(clean)-1] - '1')
	if toFile < 0 || toFile > 7 || toRank < 0 || toRank > 7 {
		return NullMove
	}
	toSq := toRank*8 + toFile

	pieceType := Pawn
	spec := clean[:len(clean)-2]
	spec = strings.ReplaceAll(spec, "x", "")
	if len(spec) > 0 && spec[0] >= 'A' && spec[0] <= 'Z' {
		switch spec[0] {
		case 'N':
			pieceType = Knight
		case 'B':
			pieceType = Bishop
		case 'R':
			pieceType = Rook
		case 'Q':
			pieceType = Queen
		case 'K':
			pieceType = King
		}
		spec = spec[1:]
	}

	disambigFile, disambigRank := -1, -1
	for i := 0; i < len(spec); i++ {
		if spec[i] >= 'a' && spec[i] <= 'h' {
			disambigFile = int(spec[i] - 'a')
		} else if spec[i] >= '1' && spec[i] <= '8' {
			disambigRank = int(spec[i] - '1')
		}
	}

	for i := 0; i < cnt; i++ {
		m := moves[i]
		if m.To() != toSq {
			continue
		}
		if pos.Mailbox[m.From()]%6 != pieceType {
			continue
		}
		if promoPiece != None && (!m.IsPromotion() || m.PromoPiece() != promoPiece) {
			continue
		}
		if disambigFile != -1 && (m.From()%8) != disambigFile {
			continue
		}
		if disambigRank != -1 && (m.From()/8) != disambigRank {
			continue
		}
		pos.MakeMove(m)
		legal := !pos.InCheck(pos.Side ^ 1)
		pos.UnmakeMove(m)
		if legal {
			return m
		}
	}
	return NullMove
}

// RunPuzzleTrainer скачивает живые задачи с Lichess API и решает их до победы (с повторными попытками)
func RunPuzzleTrainer(count int, thinkMs int) {
	fmt.Printf("=== LICHESS TACTICAL TRAINER (Iterative Retry Mode): Загружаем %d задач... ===\n", count)
	tasks := FetchLichessPuzzles(count)
	fmt.Printf("Получено %d задач. Начинаем тренировку движка (базовое время %d мс, до %d попыток)...\n\n",
		len(tasks), thinkMs, MaxRetryAttempts)

	tt := NewTranspositionTable(128)
	searcher := NewSearcher(tt)
	searcher.Threads = 4

	prevBook := useBook
	useBook = false
	defer func() { useBook = prevBook }()

	solvedFirstTry := 0
	solvedAfterRetry := 0
	var learnedEntries []PolyglotEntry

	epdFile, _ := os.OpenFile(SolvedEPDPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if epdFile != nil {
		defer epdFile.Close()
	}

	for idx, task := range tasks {
		pos := ParseFEN(task.FEN)
		allCorrect := true
		maxAttemptsUsed := 1

		for step := 0; step < len(task.Solution); step++ {
			expectedUCI := task.Solution[step]
			expectedMove := pos.ParseUCIMove(expectedUCI)
			if expectedMove == NullMove {
				allCorrect = false
				break
			}

			if step%2 == 0 {
				tt.Clear()
				ok, attempts := solvePositionWithRetries(searcher, tt, &pos, expectedMove, thinkMs)
				if attempts > maxAttemptsUsed {
					maxAttemptsUsed = attempts
				}

				if !ok {
					allCorrect = false
					fmt.Printf("[%d/%d] Задача #%s (Рейтинг %d): НЕ РЕШЕНО за %d попыток! Эталон -> %s\n",
						idx+1, len(tasks), task.ID, task.Rating, MaxRetryAttempts, expectedUCI)
				} else if attempts > 1 {
					fmt.Printf("[%d/%d] Задача #%s (Рейтинг %d): ДОЖАЛ со %d-й попытки! Ход %s подтверждён.\n",
						idx+1, len(tasks), task.ID, task.Rating, attempts, expectedUCI)
				}

				pgMove := uint16((expectedMove.From() << 6) | expectedMove.To())
				if expectedMove.IsPromotion() {
					pgMove |= uint16(expectedMove.PromoPiece()) << 12
				}
				// Чем тяжелее далась задача (больше попыток), тем выше её приоритет в памяти
				weight := uint16(1000 + (attempts-1)*500)
				learnedEntries = append(learnedEntries, PolyglotEntry{
					Key:    pos.Hash,
					Move:   pgMove,
					Weight: weight,
					Learn:  uint32(task.Rating),
				})

				if epdFile != nil {
					resTag := "1-0"
					if pos.Side == Black {
						resTag = "0-1"
					}
					fmt.Fprintf(epdFile, "%s bm %s; c9 \"%s\"; id \"%s\";\n", task.FEN, expectedUCI, resTag, task.ID)
				}
			}

			pos.MakeMove(expectedMove)
		}

		if allCorrect {
			if maxAttemptsUsed == 1 {
				solvedFirstTry++
				fmt.Printf("[%d/%d] Задача #%s (Рейтинг %d): РЕШЕНО С 1-Й ПОПЫТКИ (%s)\n",
					idx+1, len(tasks), task.ID, task.Rating, strings.Join(task.Solution, " "))
			} else {
				solvedAfterRetry++
			}
		}
	}

	if len(learnedEntries) > 0 {
		saveLearnedBook(LearnedBookPath, learnedEntries)
		polyglotBook = append(polyglotBook, learnedEntries...)
	}

	totalSolved := solvedFirstTry + solvedAfterRetry
	accuracy := 0.0
	if len(tasks) > 0 {
accuracy = float64(totalSolved) * 100.0 / float64(len(tasks))
}
fmt.Printf("\n=== ИТОГИ ТРЕНИРОВКИ ===\nС 1-й попытки: %d | Дожато после повторов: %d | Всего решено: %d/%d (%.1f%%)\nСохранено в %s: %d позиций\n",
solvedFirstTry, solvedAfterRetry, totalSolved, len(tasks), accuracy, LearnedBookPath, len(learnedEntries))
}
// SolveEPDDatabase массово решает задачи (1500-3300 Эло) с повторными попытками при ошибке
func SolveEPDDatabase(epdPath string, maxPuzzles int, thinkMs int) {
f, err := os.Open(epdPath)
if err != nil {
fmt.Printf("Не удалось открыть %s: %v\n", epdPath, err)
return
}
defer f.Close()
fmt.Printf("=== MASS LICHESS DB TRAINER (1500-3300 Elo, Retry Loop): До %d задач (база %d мс)... ===\n", maxPuzzles, thinkMs)
tt := NewTranspositionTable(128)
searcher := NewSearcher(tt)
searcher.Threads = 4
prevBook := useBook
useBook = false
defer func() { useBook = prevBook }()
scanner := bufio.NewScanner(f)
scanner.Buffer(make([]byte, 10241024), 10241024)
total, solved1st, solvedRetry := 0, 0, 0
var learnedBatch []PolyglotEntry
start := time.Now()
for scanner.Scan() {
if maxPuzzles > 0 && total >= maxPuzzles {
break
}
line := strings.TrimSpace(scanner.Text())
if line == "" || !strings.Contains(line, " bm ") {
continue
}
parts := strings.Split(line, " bm ")
fen := strings.TrimSpace(parts[0])
rest := parts[1]
bmStr := strings.TrimSpace(strings.Split(rest, ";")[0])
pos := ParseFEN(fen)
expectedMove := pos.ParseUCIMove(bmStr)
if expectedMove == NullMove {
continue
}
total++
tt.Clear()
ok, attempts := solvePositionWithRetries(searcher, tt, &pos, expectedMove, thinkMs)
if ok {
if attempts == 1 {
solved1st++
} else {
solvedRetry++
}
}
pgMove := uint16((expectedMove.From() << 6) | expectedMove.To())
if expectedMove.IsPromotion() {
pgMove |= uint16(expectedMove.PromoPiece()) << 12
}
weight := uint16(1000 + (attempts-1)*500)
learnedBatch = append(learnedBatch, PolyglotEntry{
Key:    pos.Hash,
Move:   pgMove,
Weight: weight,
Learn:  2500,
})
if len(learnedBatch) >= 250 {
saveLearnedBook(LearnedBookPath, learnedBatch)
polyglotBook = append(polyglotBook, learnedBatch...)
learnedBatch = learnedBatch[:0]
totSolved := solved1st + solvedRetry
fmt.Printf("Прогресс: %d/%d решено (1-я попытка: %d, дожато: %d | %.1f%%) | %.1f задач/сек\n",
totSolved, total, solved1st, solvedRetry, float64(totSolved)*100.0/float64(total), float64(total)/time.Since(start).Seconds())
}
}
if len(learnedBatch) > 0 {
saveLearnedBook(LearnedBookPath, learnedBatch)
polyglotBook = append(polyglotBook, learnedBatch...)
}
totSolved := solved1st + solvedRetry
fmt.Printf("\n=== ЗАВЕРШЕНО ===\nЗадач (1500-3300 Elo): %d | С 1-й попытки: %d | Дожато повторами: %d | Итого: %d (%.1f%%) | Время: %v\n",
total, solved1st, solvedRetry, totSolved, float64(totSolved)*100.0/float64(max(1, total)), time.Since(start))
}
func saveLearnedBook(path string, entries []PolyglotEntry) {
f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
if err != nil {
return
}
defer f.Close()
var buf [16]byte
for _, e := range entries {
binary.BigEndian.PutUint64(buf[0:8], e.Key)
binary.BigEndian.PutUint16(buf[8:10], e.Move)
binary.BigEndian.PutUint16(buf[10:12], e.Weight)
binary.BigEndian.PutUint32(buf[12:16], e.Learn)
_, _ = f.Write(buf[:])
}
}
func LoadLearnedPuzzles() {
f, err := os.Open(LearnedBookPath)
if err != nil {
return
}
defer f.Close()
var buf [16]byte
loaded := 0
for {
if _, err := f.Read(buf[:]); err != nil {
break
}
polyglotBook = append(polyglotBook, PolyglotEntry{
Key:    binary.BigEndian.Uint64(buf[0:8]),
Move:   binary.BigEndian.Uint16(buf[8:10]),
Weight: binary.BigEndian.Uint16(buf[10:12]),
Learn:  binary.BigEndian.Uint32(buf[12:16]),
})
loaded++
}
if loaded > 0 {
fmt.Printf("info string loaded %d learned tactical positions from %s\n", loaded, LearnedBookPath)
}
}
func ParsePuzzleCLI(args []string) bool {
if len(args) >= 2 && args[1] == "--train-puzzles" {
count := 20
thinkMs := 500
if len(args) >= 3 {
if v, err := strconv.Atoi(args[2]); err == nil && v > 0 {
count = v
}
}
if len(args) >= 4 {
if v, err := strconv.Atoi(args[3]); err == nil && v > 0 {
thinkMs = v
}
}
RunPuzzleTrainer(count, thinkMs)
return true
}
if len(args) >= 3 && args[1] == "--solve-db" {
epdFile := args[2]
maxPuzzles := 5000
thinkMs := 80
if len(args) >= 4 {
if v, err := strconv.Atoi(args[3]); err == nil && v > 0 {
maxPuzzles = v
}
}
if len(args) >= 5 {
if v, err := strconv.Atoi(args[4]); err == nil && v > 0 {
thinkMs = v
}
}
SolveEPDDatabase(epdFile, maxPuzzles, thinkMs)
return true
}
return false
}
