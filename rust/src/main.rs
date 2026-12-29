use std::io::{self, BufRead};
use std::sync::{
    Arc,
    atomic::{AtomicBool, Ordering},
};
use std::time::{Duration, Instant};

const WHITE: u8 = 0;
const BLACK: u8 = 1;
const PAWN: u8 = 0;
const KNIGHT: u8 = 1;
const BISHOP: u8 = 2;
const ROOK: u8 = 3;
const QUEEN: u8 = 4;
const KING: u8 = 5;

const INF: i32 = 30_000;

#[derive(Clone, Copy, Debug, PartialEq)]
struct Piece {
    color: u8,
    kind: u8,
}

#[derive(Clone, Copy, Debug, PartialEq)]
struct Move {
    from: usize,
    to: usize,
    promotion: Option<u8>,
}

impl Move {
    fn from_uci(text: &str) -> Option<Self> {
        if text.len() < 4 {
            return None;
        }
        let bytes = text.as_bytes();
        let from = square_name(bytes[0], bytes[1])?;
        let to = square_name(bytes[2], bytes[3])?;
        let promotion = match text.as_bytes().get(4) {
            Some(b'n') => Some(KNIGHT),
            Some(b'b') => Some(BISHOP),
            Some(b'r') => Some(ROOK),
            Some(b'q') => Some(QUEEN),
            _ => None,
        };
        Some(Move {
            from,
            to,
            promotion,
        })
    }

    fn uci(self) -> String {
        let mut text = format!(
            "{}{}",
            square_name_back(self.from),
            square_name_back(self.to)
        );
        if let Some(promotion) = self.promotion {
            text.push(match promotion {
                KNIGHT => 'n',
                BISHOP => 'b',
                ROOK => 'r',
                QUEEN => 'q',
                _ => '?',
            });
        }
        text
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn start_position_has_20_moves() {
        let mut pos = Position::start();
        assert_eq!(perft(&mut pos, 1), 20);
    }

    #[test]
    fn square_names_round_trip() {
        assert_eq!(square_name(b'a', b'1'), Some(0));
        assert_eq!(square_name_back(0), "a1");
        assert_eq!(square_name_back(63), "h8");
    }

    #[test]
    fn uci_promotion_move_round_trip() {
        let mv = Move::from_uci("a7a8q").unwrap();
        assert_eq!(mv.uci(), "a7a8q");
    }
}

#[derive(Clone)]
struct Position {
    board: [Option<Piece>; 64],
    side: u8,
}

impl Position {
    fn start() -> Self {
        Self::from_fen("rnbqkbnr/pppppppp/8/8/8/8/PPPPPPPP/RNBQKBNR w - - 0 1")
    }

    fn from_fen(fen: &str) -> Self {
        let mut board = [None; 64];
        let mut parts = fen.split_whitespace();
        let placement = parts.next().unwrap_or("");
        let side_text = parts.next().unwrap_or("w");
        let mut rank = 7usize;
        let mut file = 0usize;
        for ch in placement.chars() {
            if ch == '/' {
                rank -= 1;
                file = 0;
            } else if let Some(digit) = ch.to_digit(10) {
                file += digit as usize;
            } else {
                let (color, kind) = match ch {
                    'P' => (WHITE, PAWN),
                    'N' => (WHITE, KNIGHT),
                    'B' => (WHITE, BISHOP),
                    'R' => (WHITE, ROOK),
                    'Q' => (WHITE, QUEEN),
                    'K' => (WHITE, KING),
                    'p' => (BLACK, PAWN),
                    'n' => (BLACK, KNIGHT),
                    'b' => (BLACK, BISHOP),
                    'r' => (BLACK, ROOK),
                    'q' => (BLACK, QUEEN),
                    'k' => (BLACK, KING),
                    _ => continue,
                };
                board[rank * 8 + file] = Some(Piece { color, kind });
                file += 1;
            }
        }
        Position {
            board,
            side: if side_text == "b" { BLACK } else { WHITE },
        }
    }

    fn generate_moves(&self) -> Vec<Move> {
        let mut moves = Vec::new();
        for from in 0..64 {
            let Some(piece) = self.board[from] else {
                continue;
            };
            if piece.color != self.side {
                continue;
            }
            match piece.kind {
                PAWN => self.generate_pawn_moves(from, &mut moves),
                KNIGHT => {
                    self.generate_jump_moves(from, &[-17, -15, -10, -6, 6, 10, 15, 17], &mut moves)
                }
                BISHOP => self.generate_sliding_moves(from, &[-9, -7, 7, 9], &mut moves),
                ROOK => self.generate_sliding_moves(from, &[-8, -1, 1, 8], &mut moves),
                QUEEN => {
                    self.generate_sliding_moves(from, &[-9, -8, -7, -1, 1, 7, 8, 9], &mut moves)
                }
                KING => self.generate_jump_moves(from, &[-9, -8, -7, -1, 1, 7, 8, 9], &mut moves),
                _ => {}
            }
        }
        moves
    }

    fn generate_pawn_moves(&self, from: usize, moves: &mut Vec<Move>) {
        let rank = from / 8;
        let file = from % 8;
        let direction = if self.side == WHITE { 1isize } else { -1isize };
        let start_rank = if self.side == WHITE { 1 } else { 6 };
        let promotion_rank = if self.side == WHITE { 7 } else { 0 };

        let target = from as isize + direction * 8;
        if target >= 0 && target < 64 {
            let to = target as usize;
            if self.board[to].is_none() {
                if to / 8 == promotion_rank {
                    for &promotion in &[QUEEN, ROOK, BISHOP, KNIGHT] {
                        moves.push(Move {
                            from,
                            to,
                            promotion: Some(promotion),
                        });
                    }
                } else {
                    moves.push(Move {
                        from,
                        to,
                        promotion: None,
                    });
                    if rank == start_rank {
                        let double = (from as isize + direction * 16) as usize;
                        if self.board[double].is_none() {
                            moves.push(Move {
                                from,
                                to: double,
                                promotion: None,
                            });
                        }
                    }
                }
            }
        }

        for file_delta in [-1isize, 1isize] {
            let to_file = file as isize + file_delta;
            if to_file < 0 || to_file >= 8 {
                continue;
            }
            let target = from as isize + direction * 8 + file_delta;
            if target < 0 || target >= 64 {
                continue;
            }
            let to = target as usize;
            if let Some(target_piece) = self.board[to] {
                if target_piece.color != self.side {
                    if to / 8 == promotion_rank {
                        for &promotion in &[QUEEN, ROOK, BISHOP, KNIGHT] {
                            moves.push(Move {
                                from,
                                to,
                                promotion: Some(promotion),
                            });
                        }
                    } else {
                        moves.push(Move {
                            from,
                            to,
                            promotion: None,
                        });
                    }
                }
            }
        }
    }

    fn generate_jump_moves(&self, from: usize, offsets: &[isize], moves: &mut Vec<Move>) {
        let file = from % 8;
        let rank = from / 8;
        for &offset in offsets {
            let to = from as isize + offset;
            if !(0..64).contains(&to) {
                continue;
            }
            let to = to as usize;
            if (offset == -17
                || offset == -15
                || offset == -10
                || offset == -6
                || offset == 6
                || offset == 10
                || offset == 15
                || offset == 17)
                && ((to % 8).abs_diff(file) > 2 || (to / 8).abs_diff(rank) > 2)
            {
                continue;
            }
            if let Some(piece) = self.board[to] {
                if piece.color == self.side {
                    continue;
                }
            }
            moves.push(Move {
                from,
                to,
                promotion: None,
            });
        }
    }

    fn generate_sliding_moves(&self, from: usize, offsets: &[isize], moves: &mut Vec<Move>) {
        let start_file = from % 8;
        let start_rank = from / 8;
        for &offset in offsets {
            let mut to = from as isize;
            loop {
                let prev_file = to % 8;
                let prev_rank = to / 8;
                to += offset;
                if !(0..64).contains(&to) {
                    break;
                }
                let to_usize = to as usize;
                if (to_usize % 8).abs_diff(prev_file as usize) > 1
                    || (to_usize / 8).abs_diff(prev_rank as usize) > 1
                {
                    break;
                }
                if let Some(piece) = self.board[to_usize] {
                    if piece.color != self.side {
                        moves.push(Move {
                            from,
                            to: to_usize,
                            promotion: None,
                        });
                    }
                    break;
                }
                moves.push(Move {
                    from,
                    to: to_usize,
                    promotion: None,
                });
            }
            let _ = (start_file, start_rank);
        }
    }

    fn make_move(&mut self, mv: Move) -> Option<Piece> {
        let piece = self.board[mv.from]?;
        let captured = self.board[mv.to];
        self.board[mv.to] = Some(Piece {
            kind: mv.promotion.unwrap_or(piece.kind),
            ..piece
        });
        self.board[mv.from] = None;
        self.side ^= 1;
        Some(captured.unwrap_or(Piece {
            color: piece.color ^ 1,
            kind: 6,
        }))
    }

    fn unmake_move(&mut self, mv: Move, captured: Option<Piece>, piece: Piece) {
        self.side ^= 1;
        self.board[mv.from] = Some(piece);
        self.board[mv.to] = captured;
    }

    fn evaluate(&self) -> i32 {
        let values = [100, 320, 330, 500, 900, 20000];
        let mut score = 0;
        for sq in 0..64 {
            if let Some(piece) = self.board[sq] {
                let value = values[piece.kind as usize];
                let rank = sq / 8;
                let pst = if piece.kind == PAWN {
                    if piece.color == WHITE {
                        rank as i32 * 4
                    } else {
                        (7 - rank) as i32 * 4
                    }
                } else {
                    0
                };
                score += if piece.color == WHITE {
                    value + pst
                } else {
                    -value - pst
                };
            }
        }
        if self.side == BLACK { -score } else { score }
    }

    fn in_check(&self, color: u8) -> bool {
        let mut king = None;
        for sq in 0..64 {
            if let Some(piece) = self.board[sq] {
                if piece.color == color && piece.kind == KING {
                    king = Some(sq);
                    break;
                }
            }
        }
        let Some(king) = king else {
            return true;
        };
        let knight_offsets = [-17, -15, -10, -6, 6, 10, 15, 17];
        for offset in knight_offsets {
            let sq = king as isize + offset;
            if (0..64).contains(&sq) {
                if let Some(piece) = self.board[sq as usize] {
                    if piece.color != color && piece.kind == KNIGHT {
                        return true;
                    }
                }
            }
        }
        false
    }
}

fn square_name(file: u8, rank: u8) -> Option<usize> {
    if (b'a'..=b'h').contains(&file) && (b'1'..=b'8').contains(&rank) {
        Some(((rank - b'1') * 8 + (file - b'a')) as usize)
    } else {
        None
    }
}

fn square_name_back(sq: usize) -> String {
    format!(
        "{}{}",
        (b'a' + (sq % 8) as u8) as char,
        (b'1' + (sq / 8) as u8) as char
    )
}

fn perft(pos: &mut Position, depth: u8) -> u64 {
    if depth == 0 {
        return 1;
    }
    let moves = pos.generate_moves();
    let mut nodes = 0;
    for mv in moves {
        let Some(piece) = pos.board[mv.from] else {
            continue;
        };
        let captured = pos.make_move(mv).unwrap();
        if !pos.in_check(piece.color) {
            nodes += perft(pos, depth - 1);
        }
        pos.unmake_move(
            mv,
            if captured.kind == 6 {
                None
            } else {
                Some(captured)
            },
            piece,
        );
    }
    nodes
}

fn negamax(pos: &mut Position, depth: i32, mut alpha: i32, beta: i32, stop: &AtomicBool) -> i32 {
    if stop.load(Ordering::Relaxed) {
        return 0;
    }
    if depth <= 0 {
        return pos.evaluate();
    }
    let mut best = -INF;
    let moves = pos.generate_moves();
    if moves.is_empty() {
        return if pos.in_check(pos.side) { -INF } else { 0 };
    }
    for mv in moves {
        let Some(piece) = pos.board[mv.from] else {
            continue;
        };
        let captured = pos.make_move(mv).unwrap();
        let score = -negamax(pos, depth - 1, -beta, -alpha, stop);
        pos.unmake_move(
            mv,
            if captured.kind == 6 {
                None
            } else {
                Some(captured)
            },
            piece,
        );
        if score > best {
            best = score;
        }
        if score > alpha {
            alpha = score;
        }
        if alpha >= beta {
            break;
        }
    }
    best
}

fn search_root(pos: &mut Position, depth: i32, stop: &AtomicBool) -> Option<(Move, i32)> {
    let mut best_move = None;
    let mut best_score = -INF;
    for mv in pos.generate_moves() {
        let Some(piece) = pos.board[mv.from] else {
            continue;
        };
        let captured = pos.make_move(mv).unwrap();
        let score = -negamax(pos, depth - 1, -INF, INF, stop);
        pos.unmake_move(
            mv,
            if captured.kind == 6 {
                None
            } else {
                Some(captured)
            },
            piece,
        );
        if score > best_score {
            best_score = score;
            best_move = Some(mv);
        }
    }
    best_move.map(|mv| (mv, best_score))
}

fn main() {
    let stdin = io::stdin();
    let mut pos = Position::start();
    let stop = Arc::new(AtomicBool::new(false));

    println!("LogicFish-Rust ready");
    for line in stdin.lock().lines().map_while(Result::ok) {
        let line = line.trim();
        let mut parts = line.split_whitespace();
        let command = parts.next().unwrap_or("");
        match command {
            "uci" => {
                println!("id name LogicFish-Rust");
                println!("id author LogicFish");
                println!("uciok");
            }

            "isready" => println!("readyok"),
            "ucinewgame" => pos = Position::start(),
            "position" => {
                let first = parts.next();
                if first == Some("startpos") {
                    pos = Position::start();
                } else if first == Some("fen") {
                    let fen: Vec<&str> = parts
                        .by_ref()
                        .take_while(|token| *token != "moves")
                        .collect();
                    pos = Position::from_fen(&fen.join(" "));
                }
                if let Some(next) = parts.next() {
                    if next == "moves" {
                        for text in parts {
                            if let Some(mv) = Move::from_uci(text) {
                                let _ = pos.make_move(mv);
                            }
                        }
                    }
                }
            }
            "go" => {
                stop.store(false, Ordering::Relaxed);
                let mut depth = 5;
                let mut moves: Vec<&str> = parts.collect();
                let mut movetime = None;
                while let Some(arg) = moves.first().copied() {
                    moves.remove(0);
                    match arg {
                        "depth" => {
                            if let Some(value) = moves.first().and_then(|text| text.parse().ok()) {
                                depth = value;
                                moves.remove(0);
                            }
                        }
                        "movetime" => {
                            if let Some(value) = moves.first().and_then(|text| text.parse().ok()) {
                                movetime = Some(Duration::from_millis(value));
                                moves.remove(0);
                            }
                        }
                        _ => {}
                    }
                }
                let deadline = movetime.map(|duration| Instant::now() + duration);
                let mut best_move = None;
                for current_depth in 1..=depth {
                    if deadline.is_some_and(|deadline| Instant::now() >= deadline) {
                        break;
                    }
                    if let Some((mv, score)) = search_root(&mut pos, current_depth, &stop) {
                        best_move = Some(mv);
                        println!(
                            "info depth {} score cp {} pv {}",
                            current_depth,
                            score,
                            mv.uci()
                        );
                    }
                }
                println!(
                    "bestmove {}",
                    best_move.map_or("0000".to_string(), Move::uci)
                );
            }
            "stop" => stop.store(true, Ordering::Relaxed),
            "perft" => {
                let depth = parts.next().and_then(|text| text.parse().ok()).unwrap_or(1);
                let start = Instant::now();
                let nodes = perft(&mut pos, depth);
                println!("Perft({}): {} nodes in {:?}", depth, nodes, start.elapsed());
            }
            "quit" => break,
            _ => {}
        }
    }
}
