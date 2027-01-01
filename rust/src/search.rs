use crate::board::{Move, MoveKind, PAWN, Position, QUEEN};
use std::collections::HashMap;
use std::sync::Arc;
use std::sync::atomic::{AtomicBool, Ordering};
use std::time::Instant;

const INF: i32 = 30_000;
const MATE: i32 = 29_000;
const MAX_PLY: usize = 128;
const TT_ENTRIES_PER_MB: usize =
    1024 * 1024 / ((std::mem::size_of::<u64>() + std::mem::size_of::<TTEntry>()) * 2);
const DEFAULT_TT_ENTRIES: usize = 64 * TT_ENTRIES_PER_MB;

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
    generation: u8,
}

pub struct Searcher {
    tt: HashMap<u64, TTEntry>,
    learned: HashMap<u64, Move>,
    stop: Arc<AtomicBool>,
    deadline: Option<Instant>,
    killers: [[Option<Move>; 2]; MAX_PLY],
    history: [[[i32; 64]; 64]; 2],
    max_tt_entries: usize,
    generation: u8,
    pub nodes: u64,
}

impl Searcher {
    pub fn new(stop: Arc<AtomicBool>) -> Self {
        Self {
            tt: HashMap::new(),
            learned: HashMap::new(),
            stop,
            deadline: None,
            killers: [[None; 2]; MAX_PLY],
            history: [[[0; 64]; 64]; 2],
            max_tt_entries: DEFAULT_TT_ENTRIES,
            generation: 0,
            nodes: 0,
        }
    }

    pub fn set_deadline(&mut self, deadline: Option<Instant>) {
        self.deadline = deadline;
    }

    pub fn new_game(&mut self) {
        self.tt.clear();
        self.killers = [[None; 2]; MAX_PLY];
        self.history = [[[0; 64]; 64]; 2];
        self.nodes = 0;
        self.deadline = None;
        self.generation = self.generation.wrapping_add(1);
    }

    pub fn set_hash_size_mb(&mut self, megabytes: usize) {
        let megabytes = megabytes.clamp(1, 4096);
        self.max_tt_entries = megabytes.saturating_mul(TT_ENTRIES_PER_MB);
        self.tt.clear();
        self.tt.shrink_to_fit();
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

    fn score_to_tt(score: i32, ply: i32) -> i32 {
        if score > MATE - MAX_PLY as i32 {
            score + ply
        } else if score < -MATE + MAX_PLY as i32 {
            score - ply
        } else {
            score
        }
    }

    fn score_from_tt(score: i32, ply: i32) -> i32 {
        if score > MATE - MAX_PLY as i32 {
            score - ply
        } else if score < -MATE + MAX_PLY as i32 {
            score + ply
        } else {
            score
        }
    }

    fn move_score(&self, pos: &Position, mv: Move, tt_move: Option<Move>, ply: usize) -> i32 {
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
            let values = [100, 320, 330, 500, 900, 20_000];
            return 100_000 + values[victim as usize] - values[attacker as usize].min(900);
        }
        if ply < MAX_PLY && self.killers[ply][0] == Some(mv) {
            return 80_000;
        }
        if ply < MAX_PLY && self.killers[ply][1] == Some(mv) {
            return 70_000;
        }
        self.history[pos.side as usize][mv.from][mv.to]
    }

    fn ordered_moves(
        &self,
        pos: &Position,
        mut moves: Vec<Move>,
        tt_move: Option<Move>,
        ply: usize,
    ) -> Vec<Move> {
        moves.sort_by_key(|mv| -self.move_score(pos, *mv, tt_move, ply));
        moves
    }

    fn is_repetition(pos: &Position, path: &[u64]) -> bool {
        let key = pos.repetition_key();
        path.iter()
            .rev()
            .skip(1)
            .take(pos.halfmove as usize)
            .filter(|&&previous| previous == key)
            .count()
            >= 2
    }

    fn quiescence(
        &mut self,
        pos: &Position,
        mut alpha: i32,
        beta: i32,
        ply: usize,
        path: &mut Vec<u64>,
    ) -> i32 {
        self.nodes += 1;
        if self.out_of_time() {
            return 0;
        }
        if pos.halfmove >= 100 || pos.is_insufficient_material() || Self::is_repetition(pos, path) {
            return 0;
        }
        if ply >= MAX_PLY - 1 {
            return pos.evaluate();
        }

        let in_check = pos.in_check(pos.side);
        if !in_check {
            let stand_pat = pos.evaluate();
            if stand_pat >= beta {
                return beta;
            }
            if stand_pat > alpha {
                alpha = stand_pat;
            }
        }

        let mut moves = pos.generate_moves();
        if moves.is_empty() {
            return if in_check { -MATE + ply as i32 } else { alpha };
        }
        if !in_check {
            moves.retain(|mv| mv.is_capture(pos) || mv.promotion.is_some());
        }
        moves = self.ordered_moves(pos, moves, None, ply);

        for mv in moves {
            let mut next = pos.clone();
            next.make_move(mv);
            path.push(next.repetition_key());
            let score = -self.quiescence(&next, -beta, -alpha, ply + 1, path);
            path.pop();
            if self.out_of_time() {
                return 0;
            }
            if score >= beta {
                return beta;
            }
            if score > alpha {
                alpha = score;
            }
        }
        alpha
    }

    fn negamax(
        &mut self,
        pos: &Position,
        mut depth: i32,
        mut alpha: i32,
        beta: i32,
        ply: usize,
        path: &mut Vec<u64>,
        allow_null: bool,
    ) -> i32 {
        self.nodes += 1;
        if self.out_of_time() {
            return 0;
        }
        if ply >= MAX_PLY - 1 {
            return pos.evaluate();
        }
        if pos.halfmove >= 100 || pos.is_insufficient_material() || Self::is_repetition(pos, path) {
            return 0;
        }

        let in_check = pos.in_check(pos.side);
        if in_check {
            depth += 1;
        }
        if depth <= 0 {
            return self.quiescence(pos, alpha, beta, ply, path);
        }

        let key = pos.key();
        let original_alpha = alpha;
        if let Some(entry) = self.tt.get(&key) {
            if entry.depth >= depth {
                let score = Self::score_from_tt(entry.score, ply as i32);
                match entry.flag {
                    TTFlag::Exact => return score,
                    TTFlag::Alpha if score <= alpha => return score,
                    TTFlag::Beta if score >= beta => return score,
                    _ => {}
                }
            }
        }

        if allow_null
            && !in_check
            && depth >= 3
            && beta.abs() < MATE - MAX_PLY as i32
            && pos.has_null_move_material(pos.side)
        {
            let mut null_position = pos.clone();
            null_position.make_null_move();
            let reduction = 2 + depth / 4;
            let null_score = -self.negamax(
                &null_position,
                depth - 1 - reduction,
                -beta,
                -beta + 1,
                ply + 1,
                path,
                false,
            );
            if self.out_of_time() {
                return 0;
            }
            if null_score >= beta {
                if depth < 6
                    || self.negamax(pos, depth - reduction, beta - 1, beta, ply, path, false)
                        >= beta
                {
                    return beta;
                }
            }
        }

        let mut moves = pos.generate_moves();
        if moves.is_empty() {
            return if in_check { -MATE + ply as i32 } else { 0 };
        }

        let tt_move = self.tt.get(&key).and_then(|entry| entry.best);
        moves = self.ordered_moves(pos, moves, tt_move, ply);

        let mut best_score = -INF;
        let mut best_move = None;
        for (index, mv) in moves.into_iter().enumerate() {
            let quiet = !mv.is_capture(pos) && mv.promotion.is_none();
            let mut next = pos.clone();
            next.make_move(mv);
            path.push(next.repetition_key());

            let score = if index == 0 {
                -self.negamax(&next, depth - 1, -beta, -alpha, ply + 1, path, true)
            } else {
                let gives_check = quiet && next.in_check(next.side);
                let reduction = if quiet && !gives_check && !in_check && depth >= 3 && index >= 3 {
                    if index >= 8 { 2 } else { 1 }
                } else {
                    0
                };
                let mut score = -self.negamax(
                    &next,
                    depth - 1 - reduction,
                    -alpha - 1,
                    -alpha,
                    ply + 1,
                    path,
                    true,
                );
                if reduction > 0 && score > alpha {
                    score =
                        -self.negamax(&next, depth - 1, -alpha - 1, -alpha, ply + 1, path, true);
                }
                if score > alpha && score < beta {
                    score = -self.negamax(&next, depth - 1, -beta, -alpha, ply + 1, path, true);
                }
                score
            };
            path.pop();

            if self.out_of_time() {
                return 0;
            }
            if score > best_score {
                best_score = score;
                best_move = Some(mv);
            }
            if score > alpha {
                alpha = score;
            }
            if alpha >= beta {
                if quiet && ply < MAX_PLY {
                    if self.killers[ply][0] != Some(mv) {
                        self.killers[ply][1] = self.killers[ply][0];
                        self.killers[ply][0] = Some(mv);
                    }
                    let history = &mut self.history[pos.side as usize][mv.from][mv.to];
                    *history = (*history + depth * depth).min(16_384);
                }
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
        let should_store = self
            .tt
            .get(&key)
            .is_none_or(|entry| entry.depth <= depth || entry.generation != self.generation);
        if should_store {
            if !self.tt.contains_key(&key) && self.tt.len() >= self.max_tt_entries {
                if let Some(old_key) = self.tt.keys().next().copied() {
                    self.tt.remove(&old_key);
                }
            }
            self.tt.insert(
                key,
                TTEntry {
                    depth,
                    score: Self::score_to_tt(best_score, ply as i32),
                    flag,
                    best: best_move,
                    generation: self.generation,
                },
            );
        }
        best_score
    }

    pub fn root(&mut self, pos: &Position, depth: i32) -> Option<(Move, i32)> {
        self.root_window(pos, depth, -INF, INF)
    }

    pub fn root_window(
        &mut self,
        pos: &Position,
        depth: i32,
        mut alpha: i32,
        beta: i32,
    ) -> Option<(Move, i32)> {
        self.generation = self.generation.wrapping_add(1);
        if pos.halfmove >= 100 || pos.is_insufficient_material() {
            return None;
        }
        let key = pos.key();
        let mut moves = pos.generate_moves();
        let tt_move = self
            .tt
            .get(&key)
            .and_then(|entry| entry.best)
            .or_else(|| self.learned.get(&key).copied());
        moves = self.ordered_moves(pos, moves, tt_move, 0);

        let mut best_move = None;
        let mut best_score = -INF;
        let mut path = vec![pos.repetition_key()];
        for (index, mv) in moves.into_iter().enumerate() {
            let mut next = pos.clone();
            next.make_move(mv);
            path.push(next.repetition_key());
            let score = if index == 0 {
                -self.negamax(&next, depth - 1, -beta, -alpha, 1, &mut path, true)
            } else {
                let zero_window =
                    -self.negamax(&next, depth - 1, -alpha - 1, -alpha, 1, &mut path, true);
                if zero_window > alpha && zero_window < beta {
                    -self.negamax(&next, depth - 1, -beta, -alpha, 1, &mut path, true)
                } else {
                    zero_window
                }
            };
            path.pop();
            if self.out_of_time() {
                return None;
            }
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

        best_move.map(|mv| (mv, best_score))
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn repetition_requires_three_occurrences() {
        let mut pos = Position::start();
        pos.halfmove = 10;
        let key = pos.repetition_key();
        assert!(!Searcher::is_repetition(&pos, &[key, 1]));
        assert!(Searcher::is_repetition(&pos, &[key, 1, key, 2]));
    }

    #[test]
    fn mate_scores_are_normalized_for_transposition_table() {
        let score = MATE - 7;
        let stored = Searcher::score_to_tt(score, 4);
        assert_eq!(stored, MATE - 3);
        assert_eq!(Searcher::score_from_tt(stored, 2), MATE - 5);
    }

    #[test]
    fn narrow_root_window_matches_full_window_after_research() {
        let pos = Position::start();
        let stop = Arc::new(AtomicBool::new(false));
        let mut searcher = Searcher::new(stop);
        let full = searcher.root(&pos, 3).unwrap();
        let narrow = searcher.root_window(&pos, 3, 10_000, 10_010).unwrap();
        let recovered = searcher.root(&pos, 3).unwrap();

        assert!(narrow.1 <= 10_000);
        assert_eq!(recovered.1, full.1);
    }

    #[test]
    fn search_finds_forced_mate_in_one() {
        let pos = Position::from_fen("7k/6pp/5KQ1/8/8/8/8/8 w - - 0 1");
        let stop = Arc::new(AtomicBool::new(false));
        let mut searcher = Searcher::new(stop);

        let (best_move, score) = searcher.root(&pos, 2).unwrap();
        assert_eq!(best_move.to_string(), "g6g7");
        assert!(score > MATE - 3);
    }

    #[test]
    fn new_game_clears_search_cache_and_stats() {
        let pos = Position::start();
        let stop = Arc::new(AtomicBool::new(false));
        let mut searcher = Searcher::new(stop);
        searcher.root(&pos, 3).unwrap();
        assert!(!searcher.tt.is_empty());

        searcher.new_game();

        assert!(searcher.tt.is_empty());
        assert_eq!(searcher.nodes, 0);
    }

    #[test]
    fn resizing_hash_clears_stale_entries_and_updates_capacity() {
        let pos = Position::start();
        let stop = Arc::new(AtomicBool::new(false));
        let mut searcher = Searcher::new(stop);
        searcher.root(&pos, 2).unwrap();
        assert!(!searcher.tt.is_empty());

        searcher.set_hash_size_mb(1);

        assert!(searcher.tt.is_empty());
        assert_eq!(searcher.max_tt_entries, TT_ENTRIES_PER_MB);
    }
}
