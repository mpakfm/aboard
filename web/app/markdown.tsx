"use client";

// Files, briefs and chat share a small Markdown vocabulary. Only prose runs reach
// the board's interactive references. Code and link labels cannot contain buttons.

import { Fragment, type ReactNode, useMemo } from "react";
import { cn } from "@/lib/utils";
import { TaskLinks } from "./task-ui";

/** messagePreview keeps reply quotes and Inbox rows to one line without heading marks. */
export function messagePreview(body: string): string {
  return plainInline(body.trim().split("\n", 1)[0].replace(/^#{1,6}\s+/, ""));
}

/**
 * plainInline is a line of Markdown as it reads: emphasis, strike-through and code
 * marks dropped, a link or image as its words, escapes undone. An underscore or star
 * inside a word (snake_case, 2*3) stays, as Markdown keeps it.
 */
export function plainInline(md: string): string {
  return md
    .replace(/!\[([^\]]*)\]\([^)]*\)/g, "$1")
    .replace(/\[([^\]]+)\]\([^)]*\)/g, "$1")
    .replace(/<((?:https?|mailto):[^>\s]+)>/g, "$1")
    .replace(/`+([^`]+?)`+/g, "$1")
    .replace(/~~(\S(?:.*?\S)?)~~/g, "$1")
    .replace(/(^|[^\w*\\])(\*\*|__)(\S(?:.*?[^\s\\])?)\2(?=[^\w*]|$)/g, "$1$3")
    .replace(/(^|[^\w*\\])([*_])(\S(?:.*?[^\s\\])?)\2(?=[^\w*]|$)/g, "$1$3")
    .replace(/\\([\\`*_{}[\]()#+\-.!~>])/g, "$1");
}

type Prose = (text: string) => ReactNode;
const taskLinks: Prose = (text) => <TaskLinks text={text} />;

// Keep delimiters inside a word (snake_case, 2*3) literal. Bound nesting and
// keep matches on a single line, including on incomplete Markdown as one types.
const span = /`([^`\n]+)`|!?\[([^\[\]\n]+)\]\((https?:\/\/[^\s()<>]+(?:\([^\s()<>]*\)[^\s()<>]*)*)\)|(?<![\p{L}\p{N}_\\])(?<mark>\*\*|__|~~|\*|_)(?!\s)([^\n]{1,2048}?)(?<!\s)\k<mark>(?![\p{L}\p{N}_])/giu;

function inlines(text: string, prose: Prose, depth = 0): ReactNode {
  if (!text) return null;
  if (depth >= 3 || !/[`\[*_~]/.test(text)) return prose(text);
  const out: ReactNode[] = [];
  let start = 0;
  for (const match of text.matchAll(span)) {
    const [raw, code, label, href, mark, body] = match;
    if (match.index > start) out.push(<Fragment key={start}>{prose(text.slice(start, match.index))}</Fragment>);
    const key = match.index;
    if (code) out.push(<code key={key}>{code}</code>);
    else if (href) {
      if (raw.startsWith("!")) out.push(raw);
      else out.push(
        <a key={key} href={href} target="_blank" rel="noopener noreferrer" className="text-link underline underline-offset-[3px] hover:no-underline">
          {label}
        </a>,
      );
    } else {
      const Tag = mark === "~~" ? "del" : mark.length === 2 ? "strong" : "em";
      out.push(<Tag key={key}>{inlines(body, prose, depth + 1)}</Tag>);
    }
    start = key + raw.length;
  }
  if (!start) return prose(text);
  if (start < text.length) out.push(<Fragment key={start}>{prose(text.slice(start))}</Fragment>);
  return out;
}

type Align = "left" | "center" | "right" | undefined;
type Block =
  | { kind: "h1" | "h2" | "h3" | "p" | "pre" | "quote"; text: string }
  | { kind: "ul" | "ol"; items: string[]; start?: number }
  | { kind: "table"; head: string[]; align: Align[]; rows: string[][] };

// cells splits one table row on its unescaped pipes; the outer pipes are optional and \| is a pipe in the text.
function cells(line: string): string[] {
  let l = line.trim();
  if (l.startsWith("|")) l = l.slice(1);
  if (/(^|[^\\])(\\\\)*\|$/.test(l) && l.endsWith("|")) l = l.slice(0, -1);
  return l.split(/(?<!\\)\|/).map((c) => c.replace(/\\\|/g, "|").trim());
}

function alignOf(cell: string): Align {
  const l = cell.startsWith(":");
  const r = cell.endsWith(":");
  return l && r ? "center" : r ? "right" : l ? "left" : undefined;
}

function blocks(md: string, chat: boolean): Block[] {
  const out: Block[] = [];
  let fence: string[] | null = null;
  let marker = "";
  const lines = md.replace(/\r\n?/g, "\n").split("\n");
  for (let n = 0; n < lines.length; n++) {
    const line = lines[n];
    if (fence) {
      const end = line.match(/^ {0,3}(`{3,}|~{3,})\s*$/)?.[1];
      if (end && end[0] === marker[0] && end.length >= marker.length) {
        out.push({ kind: "pre", text: fence.join("\n") });
        fence = null;
      } else fence.push(line);
      continue;
    }
    const l = line.trimEnd();
    const opening = l.match(/^ {0,3}(`{3,}|~{3,})/);
    if (opening) {
      marker = opening[1];
      fence = [];
      continue;
    }
    // A table is a header row with a pipe, then a separator row with as many cells, then body rows.
    const next = lines[n + 1];
    if (l.includes("|") && next?.includes("|") && next.includes("-")) {
      const head = cells(l);
      const marks = cells(next);
      if (head.length === marks.length && marks.every((m) => /^:?-+:?$/.test(m))) {
        const rows: string[][] = [];
        // A wide header followed by many tiny rows must not create millions
        // of empty cells. Leave excess or mismatched rows as readable text.
        let padding = 0;
        n += 2;
        while (n < lines.length && lines[n].trim() && lines[n].includes("|")) {
          const row = cells(lines[n]);
          padding += head.length - row.length;
          if (row.length > head.length || padding > 2048) break;
          rows.push(head.map((_, i) => row[i] ?? ""));
          n++;
        }
        n--;
        out.push({ kind: "table", head, align: marks.map(alignOf), rows });
        continue;
      }
    }
    const last = out.at(-1);
    const h = l.match(/^(#{1,6}) (.*)$/);
    const ul = l.match(/^\s*[-*+•] (.*)$/);
    const ol = l.match(/^\s*(\d{1,9})[.)] (.*)$/);
    const quote = l.match(/^> ?(.*)$/);
    if (!l.trim()) out.push({ kind: "p", text: "" });
    else if (h) out.push({ kind: (["h1", "h2", "h3"] as const)[Math.min(h[1].length, 3) - 1], text: h[2] });
    else if (quote) {
      if (last?.kind === "quote") last.text += "\n" + quote[1];
      else out.push({ kind: "quote", text: quote[1] });
    } else if (ul) last?.kind === "ul" ? last.items.push(ul[1]) : out.push({ kind: "ul", items: [ul[1]] });
    else if (ol) last?.kind === "ol" ? last.items.push(ol[2]) : out.push({ kind: "ol", start: Number(ol[1]), items: [ol[2]] });
    else if (last?.kind === "p" && last.text) last.text += chat ? "\n" + line : " " + l.trim();
    else out.push({ kind: "p", text: chat ? line : l.trim() });
  }
  if (fence) out.push({ kind: "pre", text: fence.join("\n") });
  return out.filter((b) => b.kind !== "p" || b.text);
}

/** Markdown renders trusted elements only. Chat preserves hard line breaks. */
export function Markdown({ text, className, chat = false, headline, prose = taskLinks }: {
  text: string;
  className?: string;
  chat?: boolean;
  headline?: boolean;
  prose?: Prose;
}) {
  const parts = useMemo(() => blocks(text, chat), [text, chat]);
  const inline = (s: string) => inlines(s, prose);
  return (
    <div className={cn("markdown flex flex-col gap-2 break-words", chat && "chat-markdown", className)}>
      {parts.map((b, i) => {
        // The Inbox promotes an ask's first line. Keep leading tables and
        // fenced code intact instead of cutting off the header or fence.
        if (headline && !i && (b.kind === "p" || b.kind === "h1" || b.kind === "h2" || b.kind === "h3")) {
          const [title, ...rest] = b.text.split("\n");
          return <Fragment key={i}>
            <h2 className="text-headline font-bold break-words">{inline(title)}</h2>
            {rest.length > 0 && <p>{inline(rest.join("\n"))}</p>}
          </Fragment>;
        }
        switch (b.kind) {
          case "h1":
            return (
              <h3 key={i} className="text-title font-bold">
                {inline(b.text)}
              </h3>
            );
          case "h2":
            return (
              <h4 key={i} className="pt-1 font-bold">
                {inline(b.text)}
              </h4>
            );
          case "h3":
            return (
              <h5 key={i} className="text-meta font-bold">
                {inline(b.text)}
              </h5>
            );
          case "quote":
            return <blockquote key={i} className="border-l-2 border-field-border pl-3 whitespace-pre-wrap text-muted">{inline(b.text)}</blockquote>;
          case "pre":
            return (
              <pre key={i} className="overflow-x-auto rounded-control px-3 py-2 text-meta">
                <code>{b.text}</code>
              </pre>
            );
          case "table":
            return (
              <div key={i} className="max-w-full overflow-x-auto" tabIndex={0} role="region" aria-label="Table">
                <table className="border-collapse text-meta">
                  <thead>
                    <tr>
                      {b.head.map((c, j) => (
                        <th key={j} scope="col" style={{ textAlign: b.align[j] }} className="border border-rule bg-selected px-2 py-1 text-left font-bold align-bottom">
                          {inline(c)}
                        </th>
                      ))}
                    </tr>
                  </thead>
                  <tbody>
                    {b.rows.map((row, r) => (
                      <tr key={r}>
                        {row.map((c, j) => (
                          <td key={j} style={{ textAlign: b.align[j] }} className="border border-rule px-2 py-1 align-top">
                            {inline(c)}
                          </td>
                        ))}
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            );
          case "p":
            return <p key={i}>{inline(b.text)}</p>;
          case "ul":
          case "ol": {
            const List = b.kind;
            return (
              <List key={i} start={b.start} className={cn("flex flex-col gap-1 pl-5", b.kind === "ul" ? "list-disc" : "list-decimal")}>
                {b.items.map((item, j) => (
                  <li key={j}>{inline(item)}</li>
                ))}
              </List>
            );
          }
        }
      })}
    </div>
  );
}
