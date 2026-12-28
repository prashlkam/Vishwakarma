// Finding and rewriting names inside HCL text.

/**
 * Replaces references to one name with another, for example aws_vpc.main with
 * aws_vpc.core. Only code is changed: plain string content and comments that
 * happen to contain the name stay as they are, while ${...} inside a string is
 * code again.
 */
export function replaceReference(source: string, from: string, to: string): string {
  let out = "";
  for (const part of splitCode(source)) {
    out += part.code ? replaceInCode(part.text, from, to) : part.text;
  }
  return out;
}

export function mentions(source: string, name: string): boolean {
  return splitCode(source).some((p) => p.code && replaceInCode(p.text, name, "") !== p.text);
}

function replaceInCode(text: string, from: string, to: string): string {
  const escaped = from.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  // Not part of a longer name, and not the tail of data.aws_vpc.main.
  return text.replace(new RegExp(`(?<![\\w.-])${escaped}(?![\\w-])`, "g"), () => to);
}

interface Part {
  code: boolean;
  text: string;
}

function splitCode(source: string): Part[] {
  const parts: Part[] = [];
  const push = (code: boolean, text: string) => {
    const last = parts[parts.length - 1];
    if (last?.code === code) last.text += text;
    else if (text) parts.push({ code, text });
  };
  // What encloses the current position: braces, or a string or heredoc.
  const stack: ({ kind: "brace" } | { kind: "string" } | { kind: "heredoc"; end: string })[] = [];
  let i = 0;
  while (i < source.length) {
    const top = stack[stack.length - 1];
    const rest = source.slice(i, i + 2);

    if (top && top.kind !== "brace") {
      if (source.startsWith("$${", i) || source.startsWith("%%{", i)) {
        push(false, source.slice(i, i + 3));
        i += 3;
      } else if (rest === "${" || rest === "%{") {
        push(false, rest);
        stack.push({ kind: "brace" });
        i += 2;
      } else if (top.kind === "string" && source[i] === "\\") {
        push(false, rest);
        i += 2;
      } else if (top.kind === "string" && source[i] === '"') {
        push(false, '"');
        stack.pop();
        i++;
      } else if (top.kind === "heredoc" && source[i] === "\n") {
        push(false, "\n");
        i++;
        const end = source.indexOf("\n", i);
        const line = source.slice(i, end < 0 ? undefined : end);
        if (line.trim() === top.end) {
          push(false, line);
          i += line.length;
          stack.pop();
        }
      } else {
        push(false, source[i]!);
        i++;
      }
      continue;
    }

    const heredoc = /^<<-?([A-Za-z_][\w-]*)[^\n]*/.exec(rest === "<<" ? source.slice(i, i + 200) : "");
    if (heredoc) {
      push(false, heredoc[0]);
      stack.push({ kind: "heredoc", end: heredoc[1]! });
      i += heredoc[0].length;
    } else if (source[i] === "#" || rest === "//") {
      const end = source.indexOf("\n", i);
      const text = source.slice(i, end < 0 ? undefined : end);
      push(false, text);
      i += text.length;
    } else if (rest === "/*") {
      const end = source.indexOf("*/", i + 2);
      const text = source.slice(i, end < 0 ? undefined : end + 2);
      push(false, text);
      i += text.length;
    } else {
      const c = source[i]!;
      if (c === '"') {
        stack.push({ kind: "string" });
        push(false, c);
      } else {
        if (c === "{") stack.push({ kind: "brace" });
        if (c === "}") stack.pop();
        push(true, c);
      }
      i++;
    }
  }
  return parts;
}
