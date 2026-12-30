mod board;
mod search;

use board::{Position, perft};
use search::Searcher;
use std::io::{self, BufRead};
use std::sync::Arc;
use std::sync::atomic::{AtomicBool, Ordering};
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
                let _ = parts.collect::<Vec<_>>();
            }
            "ucinewgame" => {
                pos = Position::start();
                stop.store(false, Ordering::Relaxed);
            }
            "position" => {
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
                stop.store(false, Ordering::Relaxed);
                let mut depth = 6;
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
                        "infinite" => i += 1,
                        _ => i += 1,
                    }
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
                let search_stop = stop.clone();
                std::thread::spawn(move || {
                    let deadline = movetime.map(|duration| Instant::now() + duration);
                    let mut searcher = Searcher::new(search_stop);
                    searcher.set_deadline(deadline);
                    searcher.load_learned("rust/learned_moves.txt");
                    searcher.load_learned("learned_moves.txt");
                    let started = Instant::now();
                    let mut best_move = None;
                    for current_depth in 1..=depth {
                        if let Some(deadline) = deadline {
                            if Instant::now() >= deadline {
                                break;
                            }
                        }
                        if let Some((mv, score)) = searcher.root(&search_pos, current_depth) {
                            best_move = Some(mv);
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
                });
            }
            "stop" => stop.store(true, Ordering::Relaxed),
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
            "quit" => break,
            _ => {}
        }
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
}
