use crate::board::{Move, Position};
use std::collections::HashMap;
use std::sync::Arc;
use std::sync::atomic::{AtomicBool, Ordering};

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
    stop: Arc<AtomicBool>,
    pub nodes: u64,
}

impl Searcher {
    pub fn new(stop: Arc<AtomicBool>) -> Self {
        Self {
            tt: HashMap::new(),
            stop,
            nodes: 0,
        }
    }

    fn negamax(&mut self, pos: &Position, depth: i32, mut alpha: i32, beta: i32) -> i32 {
        self.nodes += 1;
        if self.stop.load(Ordering::Relaxed) {
            return 0;
        }
        if depth <= 0 {
            return pos.evaluate();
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

        if let Some(best) = self.tt.get(&key).and_then(|entry| entry.best) {
            if let Some(index) = moves.iter().position(|mv| *mv == best) {
                moves.swap(0, index);
            }
        }

        let mut best_score = -INF;
        let mut best_move = None;
        for mv in moves {
            let mut next = pos.clone();
            next.make_move(mv);
            let score = -self.negamax(&next, depth - 1, -beta, -alpha);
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
        if let Some(best) = self.tt.get(&pos.key()).and_then(|entry| entry.best) {
            if let Some(index) = moves.iter().position(|mv| *mv == best) {
                moves.swap(0, index);
            }
        }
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
            if self.stop.load(Ordering::Relaxed) {
                break;
            }
        }
        best_move.map(|mv| (mv, best_score))
    }
}
