use crate::board::{Move, MoveKind, PAWN, Position, QUEEN};
use std::collections::HashMap;
use std::sync::Arc;
use std::sync::atomic::{AtomicBool, Ordering};
use std::time::Instant;

const INF: i32 = 30_000;

#[derive(Clone, Copy)]
enum TTFlag {
    Exact,
    Alpha,
    Beta,
}

#[derive(Clone)]
struct TTEntry {
    depth: i32,
    score: i32,
    flag: TTFlag,
    best: Option<Move>,
}

pub struct Searcher {
    tt: HashMap<u64, TTEntry>,
    learned: HashMap<u64, Move>,
    stop: Arc<AtomicBool>,
    deadline: Option<Instant>,
    pub nodes: u64,
}

impl Searcher {
    pub fn new(stop: Arc<AtomicBool>) -> Self {
        Self {
            tt: HashMap::new(),
            learned: HashMap::new(),
            stop,
            deadline: None,
            nodes: 0,
        }
    }

    pub fn set_deadline(&mut self, deadline: Option<Instant>) {
        self.deadline = deadline;
    }

    pub fn load_learned(&mut self, path: &str) {
        let Ok(text) = std::fs::read_to_string(path) else {
            return;
        };
        for line in text.lines() {
            let mut fields = line.split_whitespace();
            let (Some(key), Some(uci)) = (fields.next(), fields.next()) else {
                continue;
            };
            let Ok(key) = u64::from_str_radix(key, 16) else {
                continue;
            };
            let Some(mv) = Move::from_uci(uci) else {
                continue;
            };
            self.learned.insert(key, mv);
        }
    }

    pub fn remember(&mut self, pos: &Position, mv: Move) {
        self.learned.insert(pos.key(), mv);
    }

    pub fn save_learned(&self, path: &str) -> std::io::Result<()> {
        let mut rows: Vec<_> = self.learned.iter().collect();
        rows.sort_by_key(|(key, _)| **key);
        let mut text = String::new();
        for (key, mv) in rows {
            text.push_str(&format!("{key:016x} {}\n", mv));
        }
        std::fs::write(path, text)
    }

    pub fn is_stopped(&self) -> bool {
        self.out_of_time()
    }

    fn out_of_time(&self) -> bool {
        self.stop.load(Ordering::Relaxed)
            || self
                .deadline
                .is_some_and(|deadline| Instant::now() >= deadline)
    }

    fn move_score(&self, pos: &Position, mv: Move, tt_move: Option<Move>) -> i32 {
        if Some(mv) == tt_move {
            return 1_000_000;
        }
        if mv.promotion.is_some() {
            return 900_000 + mv.promotion.unwrap_or(QUEEN) as i32 * 100;
        }
        if mv.is_capture(pos) {
            let victim = if mv.kind == MoveKind::EnPassant {
                PAWN
            } else {
                pos.piece_on(mv.to).map(|piece| piece.kind).unwrap_or(PAWN)
            };
            let attacker = pos
                .piece_on(mv.from)
                .map(|piece| piece.kind)
                .unwrap_or(PAWN);
            let victim_value = [100, 320, 330, 500, 900, 20_000];
            return 100_000 + victim_value[victim as usize] as i32
                - victim_value[attacker as usize].min(900) as i32;
        }
        0
    }

    fn ordered_moves(
        &self,
        pos: &Position,
        mut moves: Vec<Move>,
        tt_move: Option<Move>,
    ) -> Vec<Move> {
        moves.sort_by_key(|mv| -self.move_score(pos, *mv, tt_move));
        moves
    }

    fn quiescence(&mut self, pos: &Position, mut alpha: i32, beta: i32) -> i32 {
        self.nodes += 1;
        if self.out_of_time() {
            return 0;
        }

        let stand_pat = pos.evaluate();
        if stand_pat >= beta {
            return beta;
        }
        if stand_pat > alpha {
            alpha = stand_pat;
        }

        let mut captures = pos
            .generate_moves()
            .into_iter()
            .filter(|mv| mv.is_capture(pos) || mv.promotion.is_some())
            .collect::<Vec<_>>();
        captures = self.ordered_moves(pos, captures, None);

        for mv in captures {
            let mut next = pos.clone();
            next.make_move(mv);
            let score = -self.quiescence(&next, -beta, -alpha);
            if score >= beta {
                return beta;
            }
            if score > alpha {
                alpha = score;
            }
        }
        alpha
    }

    fn negamax(&mut self, pos: &Position, depth: i32, mut alpha: i32, beta: i32) -> i32 {
        self.nodes += 1;
        if self.out_of_time() {
            return 0;
        }
        if depth <= 0 {
            return self.quiescence(pos, alpha, beta);
        }

        let key = pos.key();
        let original_alpha = alpha;
        if let Some(entry) = self.tt.get(&key) {
            if entry.depth >= depth {
                match entry.flag {
                    TTFlag::Exact => return entry.score,
                    TTFlag::Alpha if entry.score <= alpha => return entry.score,
                    TTFlag::Beta if entry.score >= beta => return entry.score,
                    _ => {}
                }
            }
        }

        let mut moves = pos.generate_moves();
        if moves.is_empty() {
            return if pos.in_check(pos.side) { -INF + 1 } else { 0 };
        }

        let tt_move = self.tt.get(&key).and_then(|entry| entry.best);
        moves = self.ordered_moves(pos, moves, tt_move);

        let mut best_score = -INF;
        let mut best_move = None;
        for (index, mv) in moves.into_iter().enumerate() {
            let mut next = pos.clone();
            next.make_move(mv);

            let score = if index == 0 {
                -self.negamax(&next, depth - 1, -beta, -alpha)
            } else {
                let zero_window = -self.negamax(&next, depth - 1, -alpha - 1, -alpha);
                if zero_window > alpha && zero_window < beta {
                    -self.negamax(&next, depth - 1, -beta, -alpha)
                } else {
                    zero_window
                }
            };

            if score > best_score {
                best_score = score;
                best_move = Some(mv);
            }
            if score > alpha {
                alpha = score;
            }
            if alpha >= beta {
                break;
            }
        }

        let flag = if best_score <= original_alpha {
            TTFlag::Alpha
        } else if best_score >= beta {
            TTFlag::Beta
        } else {
            TTFlag::Exact
        };
        self.tt.insert(
            key,
            TTEntry {
                depth,
                score: best_score,
                flag,
                best: best_move,
            },
        );
        best_score
    }

    pub fn root(&mut self, pos: &Position, depth: i32) -> Option<(Move, i32)> {
        let mut moves = pos.generate_moves();
        let tt_move = self
            .tt
            .get(&pos.key())
            .and_then(|entry| entry.best)
            .or_else(|| self.learned.get(&pos.key()).copied());
        moves = self.ordered_moves(pos, moves, tt_move);

        let mut best_move = None;
        let mut best_score = -INF;
        let mut alpha = -INF;
        for mv in moves {
            let mut next = pos.clone();
            next.make_move(mv);
            let score = -self.negamax(&next, depth - 1, -INF, -alpha);
            if score > best_score {
                best_score = score;
                best_move = Some(mv);
            }
            if score > alpha {
                alpha = score;
            }
            if self.out_of_time() {
                break;
            }
        }
        best_move.map(|mv| (mv, best_score))
    }
}
