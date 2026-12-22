package main

import (
	"encoding/json"
	"fmt"
	"math/bits"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	SyzygyMaxPieces = 7
	SyzygyEndpoint  = "https://lichess.ovh"
	TbWinScore      = 20000
	TbCursedWin     = 100
)

type SyzygyMoveInfo struct {
	UCI      string `json:"uci"`
	San      string `json:"san"`
	Category string `json:"category"` // win, maybe-win, cursed-win, draw, blessed-loss, maybe-loss, loss
	DTZ      *int   `json:"dtz"`
	DTM      *int   `json:"dtm"`
}

type SyzygyResponse struct {
	Category string           `json:"category"`
	DTZ      *int             `json:"dtz"`
	DTM      *int             `json:"dtm"`
	Moves    []SyzygyMoveInfo `json:"moves"`
}

type SyzygyCache struct {
	mu      sync.RWMutex
	entries map[uint64]*SyzygyResponse
	client  *http.Client
	enabled bool
	hits    uint64
	queries uint64
}

var globalSyzygy = &SyzygyCache{
	entries: make(map[uint64]*SyzygyResponse, 16384),
	client: &http.Client{
		Timeout: 1200 * time.Millisecond,
	},
	enabled: true,
}

// PieceCount возвращает общее число фигур на доске (включая королей)
func (pos *Position) PieceCount() int {
	return bits.OnesCount64(pos.Occupied())
}

// ToFEN сериализует текущую позицию в строку FEN для запросов в Syzygy API
func (pos *Position) ToFEN() string {
	var sb strings.Builder
	const pieceChars = "PNBRQKpnbrqk"

	for rank := 7; rank >= 0; rank-- {
		empty := 0
		for file := 0; file < 8; file++ {
			sq := rank*8 + file
			code := pos.Mailbox[sq]
			if code == 12 {
				empty++
			} else {
				if empty > 0 {
					sb.WriteByte(byte('0' + empty))
					empty = 0
				}
				sb.WriteByte(pieceChars[code])
			}
		}
		if empty > 0 {
			sb.WriteByte(byte('0' + empty))
		}
		if rank > 0 {
			sb.WriteByte('/')
		}
	}

	if pos.Side == White {
		sb.WriteString(" w ")
	} else {
		sb.WriteString(" b ")
	}

	var castle strings.Builder
	if (pos.Castle & CastleWK) != 0 {
		castle.WriteByte('K')
	}
	if (pos.Castle & CastleWQ) != 0 {
		castle.WriteByte('Q')
	}
	if (pos.Castle & CastleBK) != 0 {
		castle.WriteByte('k')
	}
	if (pos.Castle & CastleBQ) != 0 {
		castle.WriteByte('q')
	}
	if castle.Len() == 0 {
		sb.WriteByte('-')
	} else {
		sb.WriteString(castle.String())
	}

	if pos.EP == -1 {
		sb.WriteString(" - ")
	} else {
		fmt.Fprintf(&sb, " %c%c ", 'a'+pos.EP%8, '1'+pos.EP/8)
	}

	fmt.Fprintf(&sb, "%d 1", pos.HalfMove)
	return sb.String()
}

// ProbeSyzygyRoot опрашивает 7-фигурную базу в корне поиска для мгновенного идеального хода
func (pos *Position) ProbeSyzygyRoot() (Move, int, bool) {
	if !globalSyzygy.enabled || pos.Castle != 0 || pos.PieceCount() > SyzygyMaxPieces {
		return NullMove, 0, false
	}

	globalSyzygy.queries++

	globalSyzygy.mu.RLock()
	cached, ok := globalSyzygy.entries[pos.Hash]
	globalSyzygy.mu.RUnlock()

	if !ok {
		fen := pos.ToFEN()
		reqURL := fmt.Sprintf("%s?fen=%s", SyzygyEndpoint, url.QueryEscape(fen))
		resp, err := globalSygy.client.Get(reqURL)
		if err != nil {
			return NullMove, 0, false
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			return NullMove, 0, false
		}

		var parsed SyzygyResponse
		if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
			return NullMove, 0, false
		}

		globalSyzygy.mu.Lock()
		globalSyzygy.entries[pos.Hash] = &parsed
		globalSyzygy.mu.Unlock()
		cached = &parsed
	} else {
		globalSyzygy.hits++
	}

	if len(cached.Moves) == 0 {
		return NullMove, 0, false
	}

	// Выбираем лучший ход по WDL/DTZ (первый в списке Lichess Tablebase уже отсортирован оптимально)
	best := cached.Moves[0]
	mv := pos.ParseUCIMove(best.UCI)
	if mv == NullMove {
		return NullMove, 0, false
	}

	score := syzygyCategoryToScore(cached.Category, cached.DTZ)
	return mv, score, true
}

func syzygyCategoryToScore(cat string, dtz *int) int {
	dist := 0
	if dtz != nil {
		if *dtz < 0 {
			dist = -*dtz
		} else {
			dist = *dtz
		}
	}

	switch cat {
	case "win", "maybe-win":
		return TbWinScore - dist*10
	case "cursed-win":
		return TbCursedWin
	case "draw":
		return 0
	case "blessed-loss":
		return -TbCursedWin
	case "loss", "maybe-loss":
		return -TbWinScore + dist*10
	default:
		return 0
	}
}
