import { Fragment, type ReactNode } from 'react';
import { CopyButton } from './CopyButton';

/**
 * Strips common Markdown syntax into clean, compact plain text suitable for
 * clamped banner previews (e.g. 3-4 line summary cards) without raw `###`,
 * `**`, or backtick noise or wasted blank lines.
 */
export function markdownToPlainText(content: string): string {
  const lines = content.replace(/\r\n/g, '\n').split('\n');
  const out: string[] = [];
  let inFence = false;

  for (const rawLine of lines) {
    const trimmed = rawLine.trim();

    if (trimmed.startsWith('```')) {
      inFence = !inFence;
      continue;
    }

    if (trimmed === '') continue;

    if (inFence) {
      out.push(trimmed);
      continue;
    }

    // Skip horizontal rules and markdown table separator rows.
    if (/^([-*_]\s*){3,}$/.test(trimmed)) continue;
    if (/^\|?(\s*:?-+:?\s*\|)+\s*:?-+:?\s*\|?$/.test(trimmed)) continue;

    let line = trimmed
      .replace(/^#{1,6}\s+/, '')
      .replace(/^>\s?/, '');

    if (/^[-*+]\s+/.test(line)) {
      line = `• ${line.replace(/^[-*+]\s+/, '')}`;
    } else if (/^\|.+\|$/.test(line)) {
      line = line
        .slice(1, -1)
        .split('|')
        .map((cell) => cell.trim())
        .filter(Boolean)
        .join(' · ');
    }

    // Strip inline Markdown formatting while preserving identifiers like snake_case.
    line = line
      .replace(/!\[([^\]]*)\]\([^)]+\)/g, '$1')
      .replace(/\[([^\]]+)\]\([^)]+\)/g, '$1')
      .replace(/`([^`]+)`/g, '$1')
      .replace(/\*\*([^*\n]+)\*\*/g, '$1')
      .replace(/__([^_\n]+)__/g, '$1')
      .replace(/~~([^~\n]+)~~/g, '$1')
      .replace(/(^|[^\w*])\*([^*\n]+)\*(?!\*)/g, '$1$2')
      .replace(/(^|[^\w_])_([^_\n]+)_(?!\w)/g, '$1$2')
      .replace(/\s+/g, ' ')
      .trim();

    if (line) {
      out.push(line);
    }
  }

  return out.join('\n');
}

function renderInline(text: string): ReactNode[] {
  const nodes: ReactNode[] = [];
  // Matches: `code`, **bold**, *italic*, [label](https://...)
  const pattern = /(`[^`]+`|\*\*[^*]+\*\*|\*[^*\n]+\*|\[[^\]]+\]\((https?:\/\/[^\s)]+)\))/g;
  let lastIdx = 0;
  let match: RegExpExecArray | null;
  let key = 0;

  while ((match = pattern.exec(text)) !== null) {
    if (match.index > lastIdx) {
      nodes.push(<Fragment key={key++}>{text.slice(lastIdx, match.index)}</Fragment>);
    }
    const token = match[0];
    if (token.startsWith('`') && token.endsWith('`')) {
      nodes.push(
        <code
          key={key++}
          className="rounded px-1.5 py-0.5 font-mono text-[0.86em] break-words [overflow-wrap:anywhere]"
          style={{
            backgroundColor: 'var(--bg-subtle)',
            color: 'var(--text-primary)',
          }}
        >
          {token.slice(1, -1)}
        </code>
      );
    } else if (token.startsWith('**') && token.endsWith('**')) {
      nodes.push(
        <strong key={key++} className="font-semibold" style={{ color: 'var(--text-primary)' }}>
          {token.slice(2, -2)}
        </strong>
      );
    } else if (token.startsWith('*') && token.endsWith('*')) {
      nodes.push(
        <em key={key++} className="italic">
          {token.slice(1, -1)}
        </em>
      );
    } else if (token.startsWith('[')) {
      const m = token.match(/^\[([^\]]+)\]\((https?:\/\/[^\s)]+)\)$/);
      if (m) {
        nodes.push(
          <a
            key={key++}
            href={m[2]}
            target="_blank"
            rel="noopener noreferrer"
            className="underline underline-offset-2 transition-opacity hover:opacity-80 break-words [overflow-wrap:anywhere]"
            style={{ color: 'var(--accent-text)' }}
          >
            {m[1]}
          </a>
        );
      } else {
        nodes.push(<Fragment key={key++}>{token}</Fragment>);
      }
    }
    lastIdx = pattern.lastIndex;
  }

  if (lastIdx < text.length) {
    nodes.push(<Fragment key={key++}>{text.slice(lastIdx)}</Fragment>);
  }
  return nodes;
}

export function Markdown({ content, className = '' }: { content: string; className?: string }) {
  const lines = content.replace(/\r\n/g, '\n').split('\n');
  const blocks: ReactNode[] = [];
  let i = 0;
  let key = 0;

  while (i < lines.length) {
    const line = lines[i];

    // Fenced code block
    if (line.trimStart().startsWith('```')) {
      const lang = line.trim().slice(3).trim();
      const codeLines: string[] = [];
      i += 1;
      while (i < lines.length && !lines[i].trimStart().startsWith('```')) {
        codeLines.push(lines[i]);
        i += 1;
      }
      i += 1; // skip closing fence
      const codeText = codeLines.join('\n');
      blocks.push(
        <div
          key={key++}
          className="relative rounded-xl border overflow-hidden my-2.5"
          style={{
            backgroundColor: 'var(--bg-terminal)',
            borderColor: 'var(--border-subtle)',
          }}
        >
          <div className="flex items-center justify-between px-3 py-1.5 border-b border-white/10 text-[11px] text-stone-400">
            <span className="font-mono">{lang || 'code'}</span>
            <CopyButton value={codeText} compact />
          </div>
          <pre className="p-3 overflow-x-auto text-xs leading-relaxed font-mono text-stone-200">
            <code>{codeText}</code>
          </pre>
        </div>
      );
      continue;
    }

    // Blank line
    if (line.trim() === '') {
      i += 1;
      continue;
    }

    // Headings
    const headingMatch = line.match(/^(#{1,3})\s+(.+)$/);
    if (headingMatch) {
      const level = headingMatch[1].length;
      const text = headingMatch[2];
      const cls =
        level === 1
          ? 'text-base font-semibold mt-4 mb-1.5'
          : level === 2
            ? 'text-sm font-semibold mt-3.5 mb-1'
            : 'text-sm font-medium mt-3 mb-1';
      blocks.push(
        <div key={key++} className={cls} style={{ color: 'var(--text-primary)' }}>
          {renderInline(text)}
        </div>
      );
      i += 1;
      continue;
    }

    // Unordered list
    if (/^\s*[-*]\s+/.test(line)) {
      const items: string[] = [];
      while (i < lines.length && /^\s*[-*]\s+/.test(lines[i])) {
        items.push(lines[i].replace(/^\s*[-*]\s+/, ''));
        i += 1;
      }
      blocks.push(
        <ul key={key++} className="list-disc pl-5 space-y-1 my-2">
          {items.map((item, idx) => (
            <li key={idx} className="leading-relaxed">
              {renderInline(item)}
            </li>
          ))}
        </ul>
      );
      continue;
    }

    // Ordered list
    if (/^\s*\d+\.\s+/.test(line)) {
      const items: string[] = [];
      while (i < lines.length && /^\s*\d+\.\s+/.test(lines[i])) {
        items.push(lines[i].replace(/^\s*\d+\.\s+/, ''));
        i += 1;
      }
      blocks.push(
        <ol key={key++} className="list-decimal pl-5 space-y-1 my-2">
          {items.map((item, idx) => (
            <li key={idx} className="leading-relaxed">
              {renderInline(item)}
            </li>
          ))}
        </ol>
      );
      continue;
    }

    // Blockquote
    if (line.trimStart().startsWith('> ')) {
      const qLines: string[] = [];
      while (i < lines.length && lines[i].trimStart().startsWith('> ')) {
        qLines.push(lines[i].replace(/^\s*>\s?/, ''));
        i += 1;
      }
      blocks.push(
        <blockquote
          key={key++}
          className="rounded-lg border px-3 py-2 my-2 text-sm leading-relaxed"
          style={{
            backgroundColor: 'var(--bg-subtle)',
            borderColor: 'var(--border-subtle)',
            color: 'var(--text-secondary)',
          }}
        >
          {renderInline(qLines.join(' '))}
        </blockquote>
      );
      continue;
    }

    // Paragraph
    const pLines: string[] = [];
    while (
      i < lines.length &&
      lines[i].trim() !== '' &&
      !lines[i].trimStart().startsWith('```') &&
      !lines[i].match(/^(#{1,3})\s+/) &&
      !/^\s*[-*]\s+/.test(lines[i]) &&
      !/^\s*\d+\.\s+/.test(lines[i]) &&
      !lines[i].trimStart().startsWith('> ')
    ) {
      pLines.push(lines[i]);
      i += 1;
    }
    blocks.push(
      <p key={key++} className="leading-relaxed my-1.5 whitespace-pre-wrap">
        {renderInline(pLines.join('\n'))}
      </p>
    );
  }

  return (
    <div
      className={`max-w-[68ch] text-sm break-words [overflow-wrap:anywhere] ${className}`}
      style={{ color: 'var(--text-secondary)' }}
    >
      {blocks}
    </div>
  );
}
