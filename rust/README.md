# LogicFish-Rust

Прототип шахматного движка на Rust с UCI-интерфейсом.

Реализованы легальная генерация ходов, рокировка, взятие на проходе,
превращения пешек, итеративный поиск с альфа-бета отсечением,
транспозиционная таблица, PERFT и основные UCI-команды.
Поиск использует PVS, quiescence и MVV-style ordering; поддерживает
`movetime`, clock/increment и остановку через `stop`.

`--train-puzzles` загружает EPD-задачи, проверяет их движком и сохраняет
решённые позиции в `learned_moves.txt`.

## Сборка

```bash
cargo build --release
```

Исполняемый файл: `target/release/logicfish_rust`.

## Запуск

```bash
./target/release/logicfish_rust
```

Основные UCI-команды:

- `uci`
- `isready`
- `ucinewgame`
- `position startpos`
- `position startpos moves e2e4 e7e5`
- `go depth 5`
- `go movetime 1000`
- `perft 1`
- `quit`
