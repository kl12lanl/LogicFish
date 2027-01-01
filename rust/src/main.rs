mod board;
mod search;

use board::{Position, perft};
use search::Searcher;
use std::io::{self, BufRead};
use std::sync::Arc;
use std::sync::Mutex;
use std::sync::atomic::{AtomicBool, Ordering};
use std::thread::JoinHandle;
use std::time::{Duration, Instant};

fn main() {
    let args: Vec<String> = std::env::args().collect();
    if args.len() >= 2 && args[1] == "--train-puzzles" {
        if let Err(error) = train_puzzles(&args) {
            eprintln!("{error}");
            std::process::exit(1);
        }
        return;
    }

    let stdin = io::stdin();
    let mut pos = Position::start();
    let stop = Arc::new(AtomicBool::new(false));
    let mut initial_searcher = Searcher::new(stop.clone());
    initial_searcher.load_learned("rust/learned_moves.txt");
    initial_searcher.load_learned("learned_moves.txt");
    let searcher = Arc::new(Mutex::new(initial_searcher));
    let mut search_thread: Option<JoinHandle<()>> = None;

    for line in stdin.lock().lines().map_while(Result::ok) {
        let line = line.trim();
        let mut parts = line.split_whitespace();
        let command = parts.next().unwrap_or("");
        match command {
            "uci" => {
                println!("id name LogicFish-Rust");
                println!("id author LogicFish");
                println!("option name Hash type spin default 64 min 1 max 4096");
                println!("uciok");
            }

            "isready" => println!("readyok"),
            "setoption" => {
                stop_search(&stop, &mut search_thread);
                let tokens: Vec<_> = parts.collect();
                if tokens.first() == Some(&"name")
                    && tokens.get(1) == Some(&"Hash")
                    && tokens.get(2) == Some(&"value")
                {
                    match tokens.get(3).and_then(|value| value.parse::<usize>().ok()) {
                        Some(megabytes) if (1..=4096).contains(&megabytes) => {
                            match searcher.lock() {
                                Ok(mut searcher) => searcher.set_hash_size_mb(megabytes),
                                Err(_) => eprintln!("Cannot resize a poisoned transposition table"),
                            }
                        }
                        _ => eprintln!("Hash size must be an integer from 1 to 4096 MB"),
                    }
                }
            }
            "ucinewgame" => {
                stop_search(&stop, &mut search_thread);
                match searcher.lock() {
                    Ok(mut searcher) => searcher.new_game(),
                    Err(_) => eprintln!("Cannot reset a poisoned search state"),
                }
                pos = Position::start();
                stop.store(false, Ordering::Relaxed);
            }
            "position" => {
                stop_search(&stop, &mut search_thread);
                stop.store(false, Ordering::Relaxed);
                if parts.next() == Some("startpos") {
                    pos = Position::start();
                } else if line.starts_with("position fen ") {
                    let fen: Vec<&str> = line
                        .strip_prefix("position fen ")
                        .unwrap_or("")
                        .split_whitespace()
                        .take_while(|token| *token != "moves")
                        .collect();
                    pos = Position::from_fen(&fen.join(" "));
                }
                if let Some(index) = line.split_whitespace().position(|value| value == "moves") {
                    for text in line.split_whitespace().skip(index + 1) {
                        if let Some(mv) = pos.parse_move(text) {
                            pos.make_move(mv);
                        }
                    }
                }
            }
            "go" => {
                stop_search(&stop, &mut search_thread);
                stop.store(false, Ordering::Relaxed);
                let mut depth = 6;
                let mut infinite = false;
                let mut movetime = None;
                let mut wtime = None;
                let mut btime = None;
                let mut winc = 0u64;
                let mut binc = 0u64;
                let mut movestogo = None;
                let args: Vec<&str> = parts.collect();
                let mut i = 0;
                while i < args.len() {
                    match args[i] {
                        "depth" => {
                            depth = args
                                .get(i + 1)
                                .and_then(|value| value.parse().ok())
                                .map(|value: i32| value.clamp(1, 64))
                                .unwrap_or(depth);
                            i += 2;
                        }
                        "movetime" => {
                            if let Some(ms) =
                                args.get(i + 1).and_then(|value| value.parse::<u64>().ok())
                            {
                                movetime = Some(Duration::from_millis(ms));
                            }
                            i += 2;
                        }
                        "wtime" => {
                            wtime = args.get(i + 1).and_then(|value| value.parse::<u64>().ok());
                            i += 2;
                        }
                        "btime" => {
                            btime = args.get(i + 1).and_then(|value| value.parse::<u64>().ok());
                            i += 2;
                        }
                        "winc" => {
                            winc = args
                                .get(i + 1)
                                .and_then(|value| value.parse::<u64>().ok())
                                .unwrap_or(0);
                            i += 2;
                        }
                        "binc" => {
                            binc = args
                                .get(i + 1)
                                .and_then(|value| value.parse::<u64>().ok())
                                .unwrap_or(0);
                            i += 2;
                        }
                        "movestogo" => {
                            movestogo = args.get(i + 1).and_then(|value| value.parse::<u64>().ok());
                            i += 2;
                        }
                        "infinite" => {
                            infinite = true;
                            i += 1;
                        }
                        _ => i += 1,
                    }
                }
                if infinite {
                    depth = 64;
                }

                if movetime.is_none() {
                    let (time, inc) = if pos.side == board::WHITE {
                        (wtime, winc)
                    } else {
                        (btime, binc)
                    };
                    if let Some(time) = time {
                        let moves = movestogo.unwrap_or(25).max(1);
                        let mut alloc = time / moves + inc * 3 / 4;
                        alloc = alloc.min(time / 2).max(10);
                        movetime = Some(Duration::from_millis(alloc));
                    }
                }

                let search_pos = pos.clone();
                let searcher = searcher.clone();
                let fallback_move = search_pos.generate_moves().first().copied();
                search_thread = Some(std::thread::spawn(move || {
                    let deadline = movetime.map(|duration| Instant::now() + duration);
                    let Ok(mut searcher) = searcher.lock() else {
                        eprintln!("Cannot acquire search state");
                        println!(
                            "bestmove {}",
                            fallback_move.map_or("0000".to_string(), |mv| mv.to_string())
                        );
                        return;
                    };
                    searcher.nodes = 0;
                    searcher.set_deadline(deadline);
                    let started = Instant::now();
                    let mut best_move = fallback_move;
                    let mut previous_score = 0;
                    for current_depth in 1..=depth {
                        if let Some(deadline) = deadline {
                            if Instant::now() >= deadline {
                                break;
                            }
                        }
                        let result = if current_depth == 1 {
                            searcher.root(&search_pos, current_depth)
                        } else {
                            let alpha = previous_score - 50;
                            let beta = previous_score + 50;
                            match searcher.root_window(&search_pos, current_depth, alpha, beta) {
                                Some((_, score)) if score <= alpha || score >= beta => {
                                    searcher.root(&search_pos, current_depth)
                                }
                                result => result,
                            }
                        };
                        if let Some((mv, score)) = result {
                            best_move = Some(mv);
                            previous_score = score;
                            let elapsed_ms = started.elapsed().as_millis().max(1) as u64;
                            println!(
                                "info depth {} score cp {} nodes {} nps {} pv {}",
                                current_depth,
                                score,
                                searcher.nodes,
                                searcher.nodes * 1000 / elapsed_ms,
                                mv
                            );
                        }
                        if searcher.is_stopped() {
                            break;
                        }
                    }
                    println!(
                        "bestmove {}",
                        best_move.map_or("0000".to_string(), |mv| mv.to_string())
                    );
                }));
            }
            "stop" => stop_search(&stop, &mut search_thread),
            "perft" => {
                let depth = parts
                    .next()
                    .and_then(|value| value.parse().ok())
                    .unwrap_or(1);
                let started = Instant::now();
                let nodes = perft(&pos, depth);
                println!(
                    "Perft({}): {} nodes in {:?}",
                    depth,
                    nodes,
                    started.elapsed()
                );
            }
            "quit" => {
                stop_search(&stop, &mut search_thread);
                break;
            }
            _ => {}
        }
    }
    stop_search(&stop, &mut search_thread);
}

fn stop_search(stop: &AtomicBool, search_thread: &mut Option<JoinHandle<()>>) {
    stop.store(true, Ordering::Relaxed);
    if let Some(handle) = search_thread.take()
        && handle.join().is_err()
    {
        eprintln!("Search worker panicked");
    }
}

fn train_puzzles(args: &[String]) -> Result<(), String> {
    let epd_path = args.get(2).map(String::as_str).unwrap_or("lichess.epd");
    let requested_limit = args
        .get(3)
        .and_then(|value| value.parse::<usize>().ok())
        .unwrap_or(1000);
    let limit = requested_limit.clamp(1, 1000);
    let movetime_ms = args
        .get(4)
        .and_then(|value| value.parse::<u64>().ok())
        .unwrap_or(100);
    let memory_path = args
        .get(5)
        .map(String::as_str)
        .unwrap_or("learned_moves.txt");

    let epd = std::fs::read_to_string(epd_path)
        .map_err(|error| format!("Cannot read puzzle file {epd_path}: {error}"))?;

    let stop = Arc::new(AtomicBool::new(false));
    let mut searcher = Searcher::new(stop);
    searcher.load_learned(memory_path);
    let mut solved = 0;
    let mut processed = 0;

    for line in epd.lines() {
        if processed >= limit {
            break;
        }
        let Some((fen, rest)) = line.split_once(" bm ") else {
            continue;
        };
        let expected = rest.split(';').next().unwrap_or("").trim();
        if expected.is_empty() {
            continue;
        }
        let pos = Position::from_fen(fen);
        processed += 1;
        searcher.set_deadline(Some(Instant::now() + Duration::from_millis(movetime_ms)));
        if let Some((mv, _)) = searcher.root(&pos, 8) {
            if mv.to_string() == expected {
                searcher.remember(&pos, mv);
                solved += 1;
            }
        }
        if processed % 25 == 0 {
            searcher
                .save_learned(memory_path)
                .map_err(|error| format!("Cannot checkpoint learned moves: {error}"))?;
            println!("Progress: {processed}/{limit} puzzles, solved {solved}");
        }
    }

    searcher
        .save_learned(memory_path)
        .map_err(|error| format!("Cannot save learned moves: {error}"))?;
    println!(
        "Processed {} puzzles, solved {}, saved memory: {}",
        processed, solved, memory_path
    );
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::board::{Move, MoveKind};

    #[test]
    fn start_position_perft_1() {
        assert_eq!(perft(&Position::start(), 1), 20);
    }

    #[test]
    fn start_position_perft_2() {
        assert_eq!(perft(&Position::start(), 2), 400);
    }

    #[test]
    fn start_position_perft_3() {
        assert_eq!(perft(&Position::start(), 3), 8902);
    }

    #[test]
    fn kiwipete_perft_3() {
        let pos = Position::from_fen(
            "r3k2r/p1ppqpb1/bn2pnp1/3PN3/1p2P3/2N2Q1p/PPPBBPPP/R3K2R w KQkq - 0 1",
        );
        assert_eq!(perft(&pos, 1), 48);
        assert_eq!(perft(&pos, 2), 2039);
        assert_eq!(perft(&pos, 3), 97_862);
    }

    #[test]
    fn rook_and_pawn_endgame_perft_4() {
        let pos = Position::from_fen("8/2p5/3p4/KP5r/1R3p1k/8/4P1P1/8 w - - 0 1");
        assert_eq!(perft(&pos, 4), 43_238);
    }

    #[test]
    fn castling_is_generated() {
        let pos = Position::from_fen("r3k2r/8/8/8/8/8/8/R3K2R w KQkq - 0 1");
        assert!(
            pos.generate_moves()
                .iter()
                .any(|mv| mv.kind == MoveKind::CastleKing)
        );
        assert!(
            pos.generate_moves()
                .iter()
                .any(|mv| mv.kind == MoveKind::CastleQueen)
        );
    }

    #[test]
    fn castling_requires_the_rook() {
        let pos = Position::from_fen("4k3/8/8/8/8/8/8/4K3 w KQ - 0 1");
        assert!(
            pos.generate_moves()
                .iter()
                .all(|mv| !matches!(mv.kind, MoveKind::CastleKing | MoveKind::CastleQueen))
        );
    }

    #[test]
    fn generated_moves_never_capture_the_enemy_king() {
        let pos = Position::from_fen("4k3/8/8/8/8/8/4R3/4K3 w - - 0 1");
        assert!(pos.generate_moves().iter().all(|mv| mv.to != 60));
    }

    #[test]
    fn en_passant_is_generated() {
        let pos = Position::from_fen("4k3/8/8/3pP3/8/8/8/4K3 w - d6 0 1");
        assert!(
            pos.generate_moves()
                .iter()
                .any(|mv| mv.kind == MoveKind::EnPassant)
        );
    }

    #[test]
    fn uci_promotion_round_trip() {
        let mv = Move::from_uci("a7a8q").unwrap();
        assert_eq!(mv.to_string(), "a7a8q");
    }

    #[test]
    fn evaluation_is_side_relative() {
        let white = Position::from_fen("4k3/8/8/8/3N4/8/8/4K3 w - - 0 1");
        let black_to_move = Position::from_fen("4k3/8/8/8/3N4/8/8/4K3 b - - 0 1");
        assert_eq!(white.evaluate(), -black_to_move.evaluate());
    }

    #[test]
    fn evaluation_rewards_passed_pawns_and_connected_pawns() {
        let advanced = Position::from_fen("4k3/P7/8/8/8/8/8/4K3 w - - 0 1");
        let starting = Position::from_fen("4k3/8/8/8/8/8/P7/4K3 w - - 0 1");
        assert!(advanced.evaluate() > starting.evaluate());

        let doubled = Position::from_fen("4k3/8/8/8/8/P7/P7/4K3 w - - 0 1");
        let connected = Position::from_fen("4k3/8/8/8/8/8/PP6/4K3 w - - 0 1");
        assert!(connected.evaluate() > doubled.evaluate());
    }

    #[test]
    fn evaluation_remains_symmetric_for_pawn_structure() {
        let white = Position::from_fen("4k3/8/3p4/2P5/8/8/PP6/4K3 w - - 0 1");
        let black_to_move = Position::from_fen("4k3/8/3p4/2P5/8/8/PP6/4K3 b - - 0 1");
        assert_eq!(white.evaluate(), -black_to_move.evaluate());
    }

    #[test]
    fn position_key_includes_the_fifty_move_clock() {
        let mut fresh = Position::start();
        let mut near_draw = Position::start();
        near_draw.halfmove = 99;
        assert_ne!(fresh.key(), near_draw.key());
        fresh.halfmove = 99;
        assert_eq!(fresh.key(), near_draw.key());
    }

    #[test]
    fn null_move_switches_turn_and_clears_en_passant() {
        let mut pos = Position::from_fen("4k3/8/8/3pP3/8/8/8/4K3 w - d6 7 12");
        pos.make_null_move();
        assert_eq!(pos.side, board::BLACK);
        assert_eq!(pos.ep, None);
        assert_eq!(pos.halfmove, 8);
        assert_eq!(pos.fullmove, 12);

        pos.make_null_move();
        assert_eq!(pos.side, board::WHITE);
        assert_eq!(pos.fullmove, 13);
    }

    #[test]
    fn null_move_is_disabled_in_minor_piece_endgames() {
        let kings_only = Position::from_fen("4k3/8/8/8/8/8/8/4K3 w - - 0 1");
        let lone_knight = Position::from_fen("4k3/8/8/8/8/8/2N5/4K3 w - - 0 1");
        let two_minors = Position::from_fen("4k3/8/8/8/8/8/2N1B3/4K3 w - - 0 1");
        let rook = Position::from_fen("4k3/8/8/8/8/8/2R5/4K3 w - - 0 1");
        assert!(!kings_only.has_null_move_material(board::WHITE));
        assert!(!lone_knight.has_null_move_material(board::WHITE));
        assert!(two_minors.has_null_move_material(board::WHITE));
        assert!(rook.has_null_move_material(board::WHITE));
    }

    #[test]
    fn insufficient_material_detects_dead_positions_only() {
        let bare_kings = Position::from_fen("4k3/8/8/8/8/8/8/4K3 w - - 0 1");
        let bishop_vs_king = Position::from_fen("4k3/8/8/8/8/8/2B5/4K3 w - - 0 1");
        let same_color_bishops = Position::from_fen("4k3/8/8/5b2/8/8/2B5/4K3 w - - 0 1");
        let opposite_color_bishops = Position::from_fen("4k3/8/8/4b3/8/8/2B5/4K3 w - - 0 1");
        let two_knights_vs_king = Position::from_fen("4k3/8/8/8/8/8/2N1N3/4K3 w - - 0 1");
        let bishop_and_pawn = Position::from_fen("4k3/8/8/8/8/8/P1B5/4K3 w - - 0 1");

        assert!(bare_kings.is_insufficient_material());
        assert!(bishop_vs_king.is_insufficient_material());
        assert!(same_color_bishops.is_insufficient_material());
        assert!(!opposite_color_bishops.is_insufficient_material());
        assert!(two_knights_vs_king.is_insufficient_material());
        assert!(!bishop_and_pawn.is_insufficient_material());
    }

    #[test]
    fn repetition_key_ignores_halfmove_clock_but_search_key_does_not() {
        let mut first = Position::start();
        let mut second = Position::start();
        first.halfmove = 5;
        second.halfmove = 45;
        assert_eq!(first.repetition_key(), second.repetition_key());
        assert_ne!(first.key(), second.key());
    }
}
