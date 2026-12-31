# LogicFish-Rust

Прототип шахматного движка на Rust с UCI-интерфейсом.

Реализованы легальная генерация ходов, рокировка, взятие на проходе,
превращения пешек, итеративный поиск с альфа-бета отсечением,
транспозиционная таблица, PERFT и основные UCI-команды.
Поиск использует PVS, quiescence и MVV-style ordering; поддерживает
`movetime`, clock/increment и остановку через `stop`.
Поиск также использует поздние сокращения тихих ходов, aspiration windows,
killer/history ordering и ограниченную транспозиционную таблицу, сохраняемую
между ходами партии.
Оценка учитывает активность фигур, центр, открытые линии ладей, пару слонов,
изолированные/сдвоенные пешки и проходные пешки.
Матчи с Stockfish по умолчанию используют 1000 мс на ход, чтобы поиск успевал
завершать более глубокие итерации.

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
