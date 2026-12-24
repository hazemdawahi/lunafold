// A small terminal for the tests: what setup writes becomes the rows that a person sees. It knows the escape codes that
// setup uses, and npx before and after it, and fails on any other. A long line takes several rows, and another width breaks
// it anew, as terminals do; a window that grows shows what had left it at the top.
import { EventEmitter } from "node:events";

export class Screen {
  columns: number;
  rows: number;
  cursor = true;
  /** The terminal of VS Code cuts the line with the cursor when the window gets narrower; others break it too. */
  cuts = false;
  /** Everything that was written, as it came. */
  written = "";
  private lines: string[][] = [[]];
  /** The cursor: a line, and a place in it. */
  private line = 0;
  private at = 0;
  /** The first row that the window shows. */
  private top = 0;

  constructor(columns = 80, rows = 24) {
    this.columns = columns;
    this.rows = rows;
  }

  feed(text: string): void {
    this.written += text;
    for (const [piece] of text.matchAll(/\u001b\[[\d;?]*[A-Za-z]|[^]/gu)) this.take(piece);
  }

  resize(columns: number, rows: number): void {
    this.columns = columns;
    this.rows = rows;
    if (this.cuts) this.lines[this.line]?.splice(columns);
    this.top = Math.max(0, this.all().length - rows);
  }

  /** Every row since the start, without spaces at its end. */
  all(): string[] {
    return this.lines.flatMap((_, i) => this.rowsOf(i)).map((row) => row.trimEnd());
  }

  /** What the window shows, without the empty rows under it. */
  window(): string[] {
    return this.all().slice(this.top, this.top + this.rows);
  }

  private rowsOf(i: number): string[] {
    const line = this.lines[i] ?? [];
    return Array.from({ length: Math.max(1, Math.ceil(line.length / this.columns)) }, (_, n) =>
      line.slice(n * this.columns, (n + 1) * this.columns).join(""),
    );
  }

  /** The cursor's row in its line. Behind a full row it stays in that row until the next character. */
  private get rowInLine(): number {
    return Math.floor(Math.max(0, this.at - (this.at === (this.lines[this.line] ?? []).length ? 1 : 0)) / this.columns);
  }

  private get row(): number {
    let row = this.rowInLine;
    for (let i = 0; i < this.line; i++) row += this.rowsOf(i).length;
    return row;
  }

  private goTo(row: number, column: number): void {
    let left = row;
    this.line = 0;
    while (left >= this.rowsOf(this.line).length) left -= this.rowsOf(this.line++).length;
    this.at = left * this.columns + column;
  }

  private take(piece: string): void {
    const line = this.lines[this.line] as string[];
    const code = /^\u001b\[([\d;?]*)([A-Za-z])$/.exec(piece);
    if (code !== null) {
      const [, n, name] = code;
      if (name === "m") return;
      if (name === "A") this.goTo(Math.max(this.top, this.row - Number(n || 1)), this.at % this.columns);
      else if (name === "J" && n === "") {
        line.length = Math.min(line.length, this.at);
        this.lines.length = this.line + 1;
        // Cleared from its start on, a row does not belong to the line over it any more.
        if (this.at > 0 && this.at % this.columns === 0) this.take("\n");
      } else if (name === "K" && (n === "" || n === "0")) line.length = Math.min(line.length, this.at);
      else if (name === "G") this.at = this.rowInLine * this.columns + Number(n || 1) - 1;
      else if (name === "h" && n === "?25") this.cursor = true;
      else if (name === "l" && n === "?25") this.cursor = false;
      else throw new Error(`the test terminal does not know ${JSON.stringify(piece)}`);
      return;
    }
    if (piece === "\r") this.at = this.rowInLine * this.columns;
    else if (piece === "\b") this.at = Math.max(0, this.at - 1);
    else if (piece === "\n") {
      if (this.line === this.lines.length - 1) this.lines.push([]);
      this.line++;
      this.at = 0;
    } else if (piece < " ") throw new Error(`the test terminal does not know ${JSON.stringify(piece)}`);
    else {
      while (line.length < this.at) line.push(" ");
      line[this.at++] = piece;
    }
    this.top = Math.max(this.top, this.row - this.rows + 1);
  }
}

/** A terminal's stream that writes to a screen; `resize` changes the window, as a person who pulls it. */
export function terminalStream(columns = 80, rows = 24) {
  const screen = new Screen(columns, rows);
  const stream = Object.assign(new EventEmitter(), {
    isTTY: true,
    columns,
    rows,
    write: (text: string) => (screen.feed(text), true),
  });
  return {
    screen,
    stream: stream as unknown as NodeJS.WriteStream,
    resize(newColumns: number, newRows: number) {
      screen.resize(newColumns, newRows);
      Object.assign(stream, { columns: newColumns, rows: newRows });
      stream.emit("resize");
    },
  };
}
