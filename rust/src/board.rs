use std::fmt;

pub const WHITE: u8 = 0;
pub const BLACK: u8 = 1;
pub const PAWN: u8 = 0;
pub const KNIGHT: u8 = 1;
pub const BISHOP: u8 = 2;
pub const ROOK: u8 = 3;
pub const QUEEN: u8 = 4;
pub const KING: u8 = 5;
pub const WK: u8 = 1;
pub const WQ: u8 = 2;
pub const BK: u8 = 4;
pub const BQ: u8 = 8;

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct Piece {
    pub color: u8,
    pub kind: u8,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum MoveKind {
    Normal,
    DoublePawn,
    EnPassant,
    CastleKing,
    CastleQueen,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct Move {
    pub from: usize,
    pub to: usize,
    pub promotion: Option<u8>,
    pub kind: MoveKind,
}

impl Move {
    pub fn is_capture(&self, pos: &Position) -> bool {
        self.kind == MoveKind::EnPassant
            || pos
                .piece_on(self.to)
                .is_some_and(|piece| piece.color != pos.side)
    }

    pub fn normal(from: usize, to: usize) -> Self {
        Self {
            from,
            to,
            promotion: None,
            kind: MoveKind::Normal,
        }
    }

    pub fn from_uci(text: &str) -> Option<Self> {
        let bytes = text.as_bytes();
        if bytes.len() < 4 {
            return None;
        }
        let from = square_name(bytes[0], bytes[1])?;
        let to = square_name(bytes[2], bytes[3])?;
        let promotion = match bytes.get(4) {
            Some(b'n') => Some(KNIGHT),
            Some(b'b') => Some(BISHOP),
            Some(b'r') => Some(ROOK),
            Some(b'q') => Some(QUEEN),
            _ => None,
        };
        Some(Self {
            from,
            to,
            promotion,
            kind: MoveKind::Normal,
        })
    }
}

impl fmt::Display for Move {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        write!(
            f,
            "{}{}",
            square_name_back(self.from),
            square_name_back(self.to)
        )?;
        if let Some(promotion) = self.promotion {
            write!(
                f,
                "{}",
                match promotion {
                    KNIGHT => 'n',
                    BISHOP => 'b',
                    ROOK => 'r',
                    QUEEN => 'q',
                    _ => '?',
                }
            )?;
        }
        Ok(())
    }
}

#[derive(Clone)]
pub struct Position {
    pub board: [Option<Piece>; 64],
    pub side: u8,
    pub castling: u8,
    pub ep: Option<usize>,
    pub halfmove: u16,
    pub fullmove: u16,
}

impl Position {
    pub fn start() -> Self {
        Self::from_fen("rnbqkbnr/pppppppp/8/8/8/8/PPPPPPPP/RNBQKBNR w KQkq - 0 1")
    }

    pub fn from_fen(fen: &str) -> Self {
        let mut board = [None; 64];
        let mut parts = fen.split_whitespace();
        let placement = parts.next().unwrap_or("");
        let side_text = parts.next().unwrap_or("w");
        let castling_text = parts.next().unwrap_or("-");
        let ep_text = parts.next().unwrap_or("-");
        let halfmove = parts.next().and_then(|v| v.parse().ok()).unwrap_or(0);
        let fullmove = parts.next().and_then(|v| v.parse().ok()).unwrap_or(1);

        let mut rank = 7usize;
        let mut file = 0usize;
        for ch in placement.chars() {
            if ch == '/' {
                rank = rank.saturating_sub(1);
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
        let mut castling = 0;
        if castling_text.contains('K') {
            castling |= WK;
        }
        if castling_text.contains('Q') {
            castling |= WQ;
        }
        if castling_text.contains('k') {
            castling |= BK;
        }
        if castling_text.contains('q') {
            castling |= BQ;
        }
        let ep = if ep_text == "-" {
            None
        } else {
            ep_text
                .as_bytes()
                .get(0)
                .zip(ep_text.as_bytes().get(1))
                .and_then(|(&f, &r)| square_name(f, r))
        };
        Self {
            board,
            side: if side_text == "b" { BLACK } else { WHITE },
            castling,
            ep,
            halfmove,
            fullmove,
        }
    }

    pub fn piece_on(&self, sq: usize) -> Option<Piece> {
        self.board.get(sq).copied().flatten()
    }

    fn pseudo_moves(&self) -> Vec<Move> {
        let mut moves = Vec::new();
        for from in 0..64 {
            let Some(piece) = self.piece_on(from) else {
                continue;
            };
            if piece.color != self.side {
                continue;
            }
            match piece.kind {
                PAWN => self.pawn_moves(from, &mut moves),
                KNIGHT => self.jump_moves(from, &[-17, -15, -10, -6, 6, 10, 15, 17], &mut moves),
                BISHOP => self.slider_moves(from, &[-9, -7, 7, 9], &mut moves),
                ROOK => self.slider_moves(from, &[-8, -1, 1, 8], &mut moves),
                QUEEN => self.slider_moves(from, &[-9, -8, -7, -1, 1, 7, 8, 9], &mut moves),
                KING => {
                    self.jump_moves(from, &[-9, -8, -7, -1, 1, 7, 8, 9], &mut moves);
                    self.castling_moves(from, &mut moves);
                }
                _ => {}
            }
        }
        moves
    }

    pub fn generate_moves(&self) -> Vec<Move> {
        self.pseudo_moves()
            .into_iter()
            .filter(|&mv| {
                if matches!(
                    self.piece_on(mv.to),
                    Some(Piece { color, kind: KING }) if color != self.side
                ) {
                    return false;
                }
                let mut next = self.clone();
                next.make_move(mv);
                !next.in_check(self.side)
            })
            .collect()
    }

    fn pawn_moves(&self, from: usize, moves: &mut Vec<Move>) {
        let piece = self.piece_on(from).unwrap();
        let rank = from / 8;
        let file = from % 8;
        let direction: isize = if piece.color == WHITE { 1 } else { -1 };
        let start_rank = if piece.color == WHITE { 1 } else { 6 };
        let promotion_rank = if piece.color == WHITE { 7 } else { 0 };

        let single = from as isize + direction * 8;
        if (0..64).contains(&single) {
            let to = single as usize;
            if self.piece_on(to).is_none() {
                if to / 8 == promotion_rank {
                    for promotion in [QUEEN, ROOK, BISHOP, KNIGHT] {
                        moves.push(Move {
                            from,
                            to,
                            promotion: Some(promotion),
                            kind: MoveKind::Normal,
                        });
                    }
                } else {
                    moves.push(Move::normal(from, to));
                    if rank == start_rank {
                        let double = (from as isize + direction * 16) as usize;
                        if (0..64).contains(&double) && self.piece_on(double as usize).is_none() {
                            moves.push(Move {
                                from,
                                to: double as usize,
                                promotion: None,
                                kind: MoveKind::DoublePawn,
                            });
                        }
                    }
                }
            }
        }

        for file_delta in [-1isize, 1isize] {
            let target_file = file as isize + file_delta;
            let target = from as isize + direction * 8 + file_delta;
            if !(0..8).contains(&target_file) || !(0..64).contains(&target) {
                continue;
            }
            let to = target as usize;
            if let Some(target_piece) = self.piece_on(to) {
                if target_piece.color != piece.color {
                    if to / 8 == promotion_rank {
                        for promotion in [QUEEN, ROOK, BISHOP, KNIGHT] {
                            moves.push(Move {
                                from,
                                to,
                                promotion: Some(promotion),
                                kind: MoveKind::Normal,
                            });
                        }
                    } else {
                        moves.push(Move::normal(from, to));
                    }
                }
            }
            if self.ep == Some(to) {
                moves.push(Move {
                    from,
                    to,
                    promotion: None,
                    kind: MoveKind::EnPassant,
                });
            }
        }
    }

    fn jump_moves(&self, from: usize, offsets: &[isize], moves: &mut Vec<Move>) {
        let file = from % 8;
        let rank = from / 8;
        for &offset in offsets {
            let target = from as isize + offset;
            if !(0..64).contains(&target) {
                continue;
            }
            let to = target as usize;
            if (to % 8).abs_diff(file) > 2 || (to / 8).abs_diff(rank) > 2 {
                continue;
            }
            if let Some(piece) = self.piece_on(to) {
                if piece.color == self.side {
                    continue;
                }
            }
            moves.push(Move::normal(from, to));
        }
    }

    fn slider_moves(&self, from: usize, offsets: &[isize], moves: &mut Vec<Move>) {
        for &offset in offsets {
            let mut to = from as isize;
            loop {
                let old_file = to % 8;
                let old_rank = to / 8;
                to += offset;
                if !(0..64).contains(&to) {
                    break;
                }
                let target = to as usize;
                if (target % 8).abs_diff(old_file as usize) > 1
                    || (target / 8).abs_diff(old_rank as usize) > 1
                {
                    break;
                }
                if let Some(piece) = self.piece_on(target) {
                    if piece.color != self.side {
                        moves.push(Move::normal(from, target));
                    }
                    break;
                }
                moves.push(Move::normal(from, target));
            }
        }
    }

    fn castling_moves(&self, from: usize, moves: &mut Vec<Move>) {
        if self.side == WHITE && from == 4 {
            if self.castling & WK != 0
                && self.piece_on(7)
                    == Some(Piece {
                        color: WHITE,
                        kind: ROOK,
                    })
                && self.piece_on(5).is_none()
                && self.piece_on(6).is_none()
                && !self.square_attacked(4, BLACK)
                && !self.square_attacked(5, BLACK)
                && !self.square_attacked(6, BLACK)
            {
                moves.push(Move {
                    from,
                    to: 6,
                    promotion: None,
                    kind: MoveKind::CastleKing,
                });
            }
            if self.castling & WQ != 0
                && self.piece_on(0)
                    == Some(Piece {
                        color: WHITE,
                        kind: ROOK,
                    })
                && self.piece_on(1).is_none()
                && self.piece_on(2).is_none()
                && self.piece_on(3).is_none()
                && !self.square_attacked(4, BLACK)
                && !self.square_attacked(3, BLACK)
                && !self.square_attacked(2, BLACK)
            {
                moves.push(Move {
                    from,
                    to: 2,
                    promotion: None,
                    kind: MoveKind::CastleQueen,
                });
            }
        }
        if self.side == BLACK && from == 60 {
            if self.castling & BK != 0
                && self.piece_on(63)
                    == Some(Piece {
                        color: BLACK,
                        kind: ROOK,
                    })
                && self.piece_on(61).is_none()
                && self.piece_on(62).is_none()
                && !self.square_attacked(60, WHITE)
                && !self.square_attacked(61, WHITE)
                && !self.square_attacked(62, WHITE)
            {
                moves.push(Move {
                    from,
                    to: 62,
                    promotion: None,
                    kind: MoveKind::CastleKing,
                });
            }
            if self.castling & BQ != 0
                && self.piece_on(56)
                    == Some(Piece {
                        color: BLACK,
                        kind: ROOK,
                    })
                && self.piece_on(57).is_none()
                && self.piece_on(58).is_none()
                && self.piece_on(59).is_none()
                && !self.square_attacked(60, WHITE)
                && !self.square_attacked(59, WHITE)
                && !self.square_attacked(58, WHITE)
            {
                moves.push(Move {
                    from,
                    to: 58,
                    promotion: None,
                    kind: MoveKind::CastleQueen,
                });
            }
        }
    }

    pub fn make_move(&mut self, mv: Move) {
        let piece = self.piece_on(mv.from).unwrap();
        let captured = self.piece_on(mv.to);
        self.board[mv.from] = None;
        if mv.kind == MoveKind::EnPassant {
            let captured_sq = if piece.color == WHITE {
                mv.to - 8
            } else {
                mv.to + 8
            };
            self.board[captured_sq] = None;
        }
        self.board[mv.to] = Some(Piece {
            kind: mv.promotion.unwrap_or(piece.kind),
            ..piece
        });
        match mv.kind {
            MoveKind::CastleKing => {
                let (rook_from, rook_to) = if piece.color == WHITE {
                    (7, 5)
                } else {
                    (63, 61)
                };
                self.board[rook_to] = self.board[rook_from];
                self.board[rook_from] = None;
            }
            MoveKind::CastleQueen => {
                let (rook_from, rook_to) = if piece.color == WHITE {
                    (0, 3)
                } else {
                    (56, 59)
                };
                self.board[rook_to] = self.board[rook_from];
                self.board[rook_from] = None;
            }
            _ => {}
        }
        if piece.kind == KING {
            self.castling &= if piece.color == WHITE {
                !(WK | WQ)
            } else {
                !(BK | BQ)
            };
        }
        if piece.kind == ROOK {
            match mv.from {
                0 => self.castling &= !WQ,
                7 => self.castling &= !WK,
                56 => self.castling &= !BQ,
                63 => self.castling &= !BK,
                _ => {}
            }
        }
        if captured.is_some() {
            match mv.to {
                0 => self.castling &= !WQ,
                7 => self.castling &= !WK,
                56 => self.castling &= !BQ,
                63 => self.castling &= !BK,
                _ => {}
            }
        }
        self.ep = if mv.kind == MoveKind::DoublePawn {
            Some(if piece.color == WHITE {
                mv.from + 8
            } else {
                mv.from - 8
            })
        } else {
            None
        };
        self.halfmove =
            if piece.kind == PAWN || captured.is_some() || mv.kind == MoveKind::EnPassant {
                0
            } else {
                self.halfmove.saturating_add(1)
            };
        if piece.color == BLACK {
            self.fullmove = self.fullmove.saturating_add(1);
        }
        self.side ^= 1;
    }

    pub fn make_null_move(&mut self) {
        self.ep = None;
        self.halfmove = self.halfmove.saturating_add(1);
        if self.side == BLACK {
            self.fullmove = self.fullmove.saturating_add(1);
        }
        self.side ^= 1;
    }

    pub fn has_null_move_material(&self, color: u8) -> bool {
        let mut minors = 0;
        let mut major = false;
        for piece in self.board.iter().flatten() {
            if piece.color != color {
                continue;
            }
            match piece.kind {
                KNIGHT | BISHOP => minors += 1,
                ROOK | QUEEN => major = true,
                _ => {}
            }
        }
        major || minors >= 2
    }

    pub fn is_insufficient_material(&self) -> bool {
        let mut minors_by_color = [0usize; 2];
        let mut bishops_by_square_color = [0usize; 2];
        let mut total_minors = 0usize;
        let mut knights_by_side = [0usize; 2];
        let mut bishops_only = true;

        for (square, piece) in self.board.iter().enumerate() {
            let Some(piece) = piece else { continue };
            match piece.kind {
                PAWN | ROOK | QUEEN => return false,
                KNIGHT => {
                    total_minors += 1;
                    minors_by_color[piece.color as usize] += 1;
                    knights_by_side[piece.color as usize] += 1;
                    bishops_only = false;
                }
                BISHOP => {
                    total_minors += 1;
                    minors_by_color[piece.color as usize] += 1;
                    bishops_by_square_color[(square / 8 + square % 8) % 2] += 1;
                }
                _ => {}
            }
        }

        total_minors <= 1
            || (bishops_only
                && (bishops_by_square_color[0] == 0 || bishops_by_square_color[1] == 0))
            || (knights_by_side[0] == 2 && minors_by_color[1] == 0)
            || (knights_by_side[1] == 2 && minors_by_color[0] == 0)
    }

    pub fn parse_move(&self, text: &str) -> Option<Move> {
        let requested = Move::from_uci(text)?;
        self.generate_moves().into_iter().find(|mv| {
            mv.from == requested.from
                && mv.to == requested.to
                && mv.promotion == requested.promotion
        })
    }

    fn king_square(&self, color: u8) -> Option<usize> {
        (0..64).find(|&sq| {
            matches!(self.piece_on(sq),
            Some(Piece { color: c, kind: KING }) if c == color)
        })
    }

    pub fn square_attacked(&self, sq: usize, by: u8) -> bool {
        for file_delta in [-1isize, 1isize] {
            let target = if by == WHITE {
                sq as isize - 8 + file_delta
            } else {
                sq as isize + 8 + file_delta
            };
            if (0..64).contains(&target)
                && (target as usize % 8).abs_diff(sq % 8) == 1
                && matches!(self.piece_on(target as usize), Some(Piece { color: c, kind: PAWN }) if c == by)
            {
                return true;
            }
        }
        for &offset in &[-17, -15, -10, -6, 6, 10, 15, 17] {
            let target = sq as isize + offset;
            if (0..64).contains(&target) {
                let to = target as usize;
                if (to % 8).abs_diff(sq % 8) <= 2
                    && matches!(self.piece_on(to), Some(Piece { color: c, kind: KNIGHT }) if c == by)
                {
                    return true;
                }
            }
        }
        for &offset in &[-9, -7, 7, 9] {
            let mut to = sq as isize;
            loop {
                let old_file = to % 8;
                to += offset;
                if !(0..64).contains(&to) {
                    break;
                }
                let target = to as usize;
                if (target % 8).abs_diff(old_file as usize) > 1 {
                    break;
                }
                if let Some(piece) = self.piece_on(target) {
                    if piece.color == by && (piece.kind == BISHOP || piece.kind == QUEEN) {
                        return true;
                    }
                    break;
                }
            }
        }
        for &offset in &[-8, -1, 1, 8] {
            let mut to = sq as isize;
            loop {
                let old_file = to % 8;
                let old_rank = to / 8;
                to += offset;
                if !(0..64).contains(&to) {
                    break;
                }
                let target = to as usize;
                if (target % 8).abs_diff(old_file as usize) > 1
                    || (target / 8).abs_diff(old_rank as usize) > 1
                {
                    break;
                }
                if let Some(piece) = self.piece_on(target) {
                    if piece.color == by && (piece.kind == ROOK || piece.kind == QUEEN) {
                        return true;
                    }
                    break;
                }
                let _ = old_rank;
            }
        }
        for offset in [-9, -8, -7, -1, 1, 7, 8, 9] {
            let target = sq as isize + offset;
            if (0..64).contains(&target) {
                let to = target as usize;
                if (to % 8).abs_diff(sq % 8) <= 1
                    && matches!(self.piece_on(to), Some(Piece { color: c, kind: KING }) if c == by)
                {
                    return true;
                }
            }
        }
        false
    }

    pub fn in_check(&self, color: u8) -> bool {
        self.king_square(color)
            .map(|sq| self.square_attacked(sq, color ^ 1))
            .unwrap_or(true)
    }

    pub fn evaluate(&self) -> i32 {
        let values = [100, 320, 330, 500, 900, 20_000];
        let mut score = 0i32;
        let mut bishops = [0; 2];
        let has_queen = self.board.iter().flatten().any(|piece| piece.kind == QUEEN);
        let mut pawns_by_file = [[0u8; 8]; 2];
        for (sq, piece) in self.board.iter().enumerate() {
            if let Some(piece) = piece {
                if piece.kind == PAWN {
                    pawns_by_file[piece.color as usize][sq % 8] += 1;
                }
            }
        }
        for sq in 0..64 {
            if let Some(piece) = self.piece_on(sq) {
                let file = sq % 8;
                let rank = sq / 8;
                let relative_rank = if piece.color == WHITE { rank } else { 7 - rank };
                let center_distance = (2 * file as i32 - 7).abs() + (2 * rank as i32 - 7).abs();
                let center = 7 - center_distance / 2;
                let pst = match piece.kind {
                    PAWN => relative_rank as i32 * 5 + i32::from((2..=5).contains(&file)) * 4,
                    KNIGHT => center * 8,
                    BISHOP => {
                        bishops[piece.color as usize] += 1;
                        center * 4
                    }
                    QUEEN => center * 2,
                    ROOK => {
                        i32::from(relative_rank == 6) * 10
                            + i32::from(pawns_by_file[WHITE as usize][file] == 0) * 4
                            + i32::from(pawns_by_file[BLACK as usize][file] == 0) * 4
                    }
                    KING if has_queen => -center * 5,
                    KING => center * 5,
                    _ => 0,
                };
                let value = values[piece.kind as usize] + pst;
                score += if piece.color == WHITE { value } else { -value };
            }
        }
        for color in [WHITE, BLACK] {
            let sign = if color == WHITE { 1 } else { -1 };
            for file in 0..8 {
                let count = pawns_by_file[color as usize][file];
                score -= sign * i32::from(count.saturating_sub(1)) * 12;
            }
            for (sq, piece) in self.board.iter().enumerate() {
                let Some(piece) = piece else { continue };
                if piece.color != color || piece.kind != PAWN {
                    continue;
                }
                let file = sq % 8;
                let rank = sq / 8;
                let relative_rank = if color == WHITE { rank } else { 7 - rank };
                let isolated = (file == 0 || pawns_by_file[color as usize][file - 1] == 0)
                    && (file == 7 || pawns_by_file[color as usize][file + 1] == 0);
                if isolated {
                    score -= sign * 10;
                }
                let passed = (0..64).all(|other_sq| {
                    let Some(other) = self.piece_on(other_sq) else {
                        return true;
                    };
                    if other.color == color || other.kind != PAWN {
                        return true;
                    }
                    let other_file = other_sq % 8;
                    let other_rank = other_sq / 8;
                    let ahead = if color == WHITE {
                        other_rank > rank
                    } else {
                        other_rank < rank
                    };
                    !ahead || other_file.abs_diff(file) > 1
                });
                if passed {
                    let bonuses = [0, 0, 8, 16, 28, 45, 70, 0];
                    score += sign * bonuses[relative_rank as usize];
                }
            }
        }
        for color in [WHITE, BLACK] {
            if bishops[color as usize] >= 2 {
                score += if color == WHITE { 28 } else { -28 };
            }
        }
        if self.side == BLACK { -score } else { score }
    }

    pub fn key(&self) -> u64 {
        self.repetition_key() ^ (self.halfmove as u64).wrapping_mul(0x9e3779b97f4a7c15)
    }

    pub fn repetition_key(&self) -> u64 {
        let mut key = 0xcbf29ce484222325u64;
        for (sq, piece) in self.board.iter().enumerate() {
            if let Some(piece) = piece {
                let code = ((piece.color as u64) << 3) | piece.kind as u64;
                key ^= code.wrapping_mul((sq as u64).wrapping_add(1));
                key = key.rotate_left(7);
            }
        }
        key ^ (self.side as u64) ^ ((self.castling as u64) << 8) ^ (self.ep.unwrap_or(64) as u64)
    }
}

pub fn square_name(file: u8, rank: u8) -> Option<usize> {
    if (b'a'..=b'h').contains(&file) && (b'1'..=b'8').contains(&rank) {
        Some(((rank - b'1') * 8 + (file - b'a')) as usize)
    } else {
        None
    }
}

pub fn square_name_back(sq: usize) -> String {
    format!(
        "{}{}",
        (b'a' + (sq % 8) as u8) as char,
        (b'1' + (sq / 8) as u8) as char
    )
}

pub fn perft(pos: &Position, depth: u8) -> u64 {
    if depth == 0 {
        return 1;
    }
    let mut nodes = 0;
    for mv in pos.generate_moves() {
        let mut next = pos.clone();
        next.make_move(mv);
        nodes += perft(&next, depth - 1);
    }
    nodes
}
