package main

import (
	"bufio"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

type UCIEngine struct {
	name   string
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Scanner
}

func StartUCIEngine(name, binPath string, hashMB, threads int) (*UCIEngine, error) {
	cmd := exec.Command(binPath)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}

	scanner := bufio.NewScanner(stdoutPipe)
	scanner.Buffer(make([]byte, 1024*1024), 1024*1024)

	eng := &UCIEngine{
		name:   name,
		cmd:    cmd,
		stdin:  stdin,
		stdout: scanner,
	}

	eng.Send("uci")
	eng.WaitFor("uciok", 5*time.Second)
	eng.Send(fmt.Sprintf("setoption name Hash value %d", hashMB))
	eng.Send(fmt.Sprintf("setoption name Threads value %d", threads))
	eng.Send("isready")
	eng.WaitFor("readyok", 5*time.Second)
	return eng, nil
}

func (e *UCIEngine) Send(cmd string) {
	_, _ = fmt.Fprintln(e.stdin, cmd)
}

func (e *UCIEngine) WaitFor(prefix string, timeout time.Duration) string {
	done := make(chan string, 1)
	go func() {
		for e.stdout.Scan() {
			line := strings.TrimSpace(e.stdout.Text())
			if strings.HasPrefix(line, prefix) {
				done <- line
				return
			}
		}
		done <- ""
	}()

	select {
	case res := <-done:
		return res
	case <-time.After(timeout):
		return ""
	}
}

func (e *UCIEngine) Close() {
	e.Send("quit")
	_ = e.cmd.Wait()
}

// RunArenaMatch запускает матч из numGames партий между движком A и движком B
func RunArenaMatch(binA, binB string, numGames int, baseMs, incMs int) {
	fmt.Printf("=== ARENA MATCH: AlphaFish-Go vs Opponent (%d games, %d+%d ms) ===\n", numGames, baseMs, incMs)

	engA, err := StartUCIEngine("AlphaFish-Go", binA, 64, 1)
	if err != nil {
		fmt.Printf("Ошибка запуска %s: %v\n", binA, err)
		return
	}
	defer engA.Close()

	engB, err := StartUCIEngine("Opponent", binB, 64, 1)
	if err != nil {
		fmt.Printf("Ошибка запуска %s: %v\n", binB, err)
		return
	}
	defer engB.Close()

	pgnFile, _ := os.Create("arena_games.pgn")
	defer pgnFile.Close()

	winsA, draws, winsB := 0, 0, 0

	// Разнообразные дебютные табии со сменой цветов
	openings := [][]string{
		{},
		{"e2e4", "e7e5", "g1f3", "b8c6"},
		{"d2d4", "g8f6", "c2c4", "e7e6"},
		{"e2e4", "c7c5", "g1f3", "d7d6"},
		{"c2c4", "e7e5", "b1c3", "g8f6"},
		{"d2d4", "d7d5", "c2c4", "c7c6"},
		{"e2e4", "e7e6", "d2d4", "d7d5"},
		{"g1f3", "d7d5", "g2g3", "g8f6"},
	}

	for g := 1; g <= numGames; g++ {
		whiteIsA := (g % 2) == 1
		whiteEng, blackEng := engA, engB
		if !whiteIsA {
			whiteEng, blackEng = engB, engA
		}

		whiteEng.Send("ucinewgame")
		blackEng.Send("ucinewgame")
		whiteEng.Send("isready")
		whiteEng.WaitFor("readyok", 5*time.Second)
		blackEng.Send("isready")
		blackEng.WaitFor("readyok", 5*time.Second)

		pos := NewStartPos()
		var moveList []string
		opening := openings[((g-1)/2)%len(openings)]
		for _, uci := range opening {
			mv := pos.ParseUCIMove(uci)
			if mv != NullMove {
				pos.MakeMove(mv)
				moveList = append(moveList, uci)
			}
		}

		wTime, bTime := baseMs, baseMs
		result := "1/2-1/2"
		reason := "draw"

		for ply := 0; ply < 350; ply++ {
			var moves [256]Move
			cnt := pos.GenerateMoves(&moves)
			hasLegal := false
			for i := 0; i < cnt; i++ {
				pos.MakeMove(moves[i])
				if !pos.InCheck(pos.Side ^ 1) {
					hasLegal = true
				}
				pos.UnmakeMove(moves[i])
				if hasLegal {
					break
				}
			}

			if !hasLegal {
				if pos.InCheck(pos.Side) {
					if pos.Side == White {
						result = "0-1"
					} else {
						result = "1-0"
					}
					reason = "checkmate"
				} else {
					result = "1/2-1/2"
					reason = "stalemate"
				}
				break
			}

			if pos.HalfMove >= 100 || pos.IsRepetition() {
				result = "1/2-1/2"
				reason = "rule50/repetition"
				break
			}

			activeEng := whiteEng
			if pos.Side == Black {
				activeEng = blackEng
			}

			posCmd := "position startpos"
			if len(moveList) > 0 {
				posCmd += " moves " + strings.Join(moveList, " ")
			}
			activeEng.Send(posCmd)

			startThink := time.Now()
			activeEng.Send(fmt.Sprintf("go wtime %d btime %d winc %d binc %d", max(10, wTime), max(10, bTime), incMs, incMs))
			resp := activeEng.WaitFor("bestmove", 30*time.Second)
			spent := int(time.Since(startThink).Milliseconds())

			if pos.Side == White {
				wTime = wTime - spent + incMs
				if wTime <= 0 {
					result = "0-1"
					reason = "time forfeit"
					break
				}
			} else {
				bTime = bTime - spent + incMs
				if bTime <= 0 {
					result = "1-0"
					reason = "time forfeit"
					break
				}
			}

			fields := strings.Fields(resp)
			if len(fields) < 2 || fields[1] == "0000" {
				if pos.Side == White {
					result = "0-1"
				} else {
					result = "1-0"
				}
				reason = "illegal/null move"
				break
			}

			bestUCI := fields[1]
			mv := pos.ParseUCIMove(bestUCI)
			if mv == NullMove {
				if pos.Side == White {
					result = "0-1"
				} else {
					result = "1-0"
				}
				reason = "invalid move: " + bestUCI
				break
			}

			pos.MakeMove(mv)
			moveList = append(moveList, bestUCI)
		}

		switch result {
		case "1-0":
			if whiteIsA {
				winsA++
			} else {
				winsB++
			}
		case "0-1":
			if !whiteIsA {
				winsA++
			} else {
				winsB++
			}
		default:
			draws++
		}

		total := float64(winsA + draws + winsB)
		score := (float64(winsA) + 0.5*float64(draws)) / total
		eloStr := "N/A"
		if score > 0.001 && score < 0.999 {
			eloDiff := -400.0 * math.Log10(1.0/score-1.0)
			eloStr = fmt.Sprintf("%+.1f", eloDiff)
		}

		fmt.Printf("Game %2d/%d | %s vs %s -> %s (%s) | Score: +%d =%d -%d | Elo diff: %s\n",
			g, numGames, whiteEng.name, blackEng.name, result, reason, winsA, draws, winsB, eloStr)

		if pgnFile != nil {
			fmt.Fprintf(pgnFile, "[Event \"AlphaFish-Go Arena\"]\n[Round \"%d\"]\n[White \"%s\"]\n[Black \"%s\"]\n[Result \"%s\"]\n\n%s %s\n\n",
				g, whiteEng.name, blackEng.name, result, strings.Join(moveList, " "), result)
		}
	}
}

// checkCLIModes обрабатывает флаги --arena и --tune до входа в цикл UCI
func checkCLIModes(args []string) bool {
	if len(args) >= 2 && args[1] == "--tune" {
		path := "dataset.epd"
		if len(args) >= 3 {
			path = args[2]
		}
		RunTexelTuning(path, 20)
		return true
	}
	if len(args) >= 3 && args[1] == "--arena" {
		oppBin := args[2]
		games := 20
		baseMs := 10000
		incMs := 100
		if len(args) >= 4 {
			if v, err := strconv.Atoi(args[3]); err == nil {
				games = v
			}
		}
		if len(args) >= 5 {
			if v, err := strconv.Atoi(args[4]); err == nil {
				baseMs = v
			}
		}
		if len(args) >= 6 {
			if v, err := strconv.Atoi(args[5]); err == nil {
				incMs = v
			}
		}
		selfBin, _ := os.Executable()
		RunArenaMatch(selfBin, oppBin, games, baseMs, incMs)
		return true
	}
	return false
}
