package main

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

func main() {
	initZobrist()
	initAttackTables()
	initLMR()

	pos := NewStartPos()
	tt := NewTranspositionTable(64)
	searcher := NewSearcher(tt)

	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 1024*1024), 1024*1024)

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
			fmt.Println("uciok")

		case "isready":
			fmt.Println("readyok")

		case "setoption":
			handleSetOption(tokens, &tt, searcher)

		case "ucinewgame":
			tt.Clear()
			pos = NewStartPos()

		case "position":
			pos = parsePosition(tokens)

		case "go":
			limits := parseGo(tokens, pos.Side)
			go func(p Position, lim SearchLimits) {
				bm := searcher.Think(&p, lim)
				fmt.Printf("bestmove %s\n", bm.String())
			}(pos, limits)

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

		case "quit":
			searcher.Stop()
			return
		}
	}
}

func handleSetOption(tokens []string, tt **TranspositionTable, searcher *Searcher) {
	var name, val string
	for i := 1; i < len(tokens); i++ {
		if tokens[i] == "name" && i+1 < len(tokens) {
			name = strings.ToLower(tokens[i+1])
		} else if tokens[i] == "value" && i+1 < len(tokens) {
			val = tokens[i+1]
		}
	}
	switch name {
	case "hash":
		if mb, err := strconv.Atoi(val); err == nil && mb > 0 {
			*tt = NewTranspositionTable(mb)
			searcher.TT = *tt
		}
	case "threads":
		if t, err := strconv.Atoi(val); err == nil && t >= 1 && t <= 32 {
			searcher.Threads = t
		}
	}
}

func parsePosition(tokens []string) Position {
	var pos Position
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
	return pos
}

func parseGo(tokens []string, side int) SearchLimits {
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

	if infinite {
		return lim
	}
	if movetime > 0 {
		lim.HardLimit = time.Duration(movetime) * time.Millisecond
		lim.SoftLimit = lim.HardLimit
		return lim
	}

	myTime, myInc := wtime, winc
	if side == Black {
		myTime, myInc = btime, binc
	}
	if myTime > 0 {
		mtg := 25
		if movestogo > 0 {
			mtg = movestogo
		}
		alloc := myTime/mtg + myInc*3/4
		if alloc > myTime/2 {
			alloc = myTime / 2
		}
		if alloc < 10 {
			alloc = 10
		}
		lim.SoftLimit = time.Duration(alloc) * time.Millisecond
		lim.HardLimit = time.Duration(alloc*3) * time.Millisecond
		if lim.HardLimit > time.Duration(myTime-30)*time.Millisecond {
			lim.HardLimit = time.Duration(max(10, myTime-30)) * time.Millisecond
		}
	}
	return lim
}
