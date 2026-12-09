#!/usr/bin/env node
// Static lint guard for FeedbackKit SwiftUI keyboard dismissal.
// Fails CI when:
//   1. A scrollable container in Sources/FeedbackKit that can host text input lacks `.feedbackKeyboardDismissal()`.
//   2. Code outside Sources/FeedbackKit/FeedbackKeyboardDismissal.swift uses a raw dismissal modifier
//      (`.scrollDismissesKeyboard`, `.dismissesKeyboard`) or raw UIKit/tap-gesture dismissal (`resignFirstResponder`,
//      `.endEditing(...)`, or `.onTapGesture` clearing focus/keyboard).

import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const SANCTIONED_HELPER_PATH = "Sources/FeedbackKit/FeedbackKeyboardDismissal.swift";
const PACKAGE_SOURCE_PREFIX = "Sources/FeedbackKit/";

const TEXT_INPUT_INDICATORS = [
  /\bTextField\s*\(/,
  /\bSecureField\s*\(/,
  /\bTextEditor\s*\(/,
  /\bSessionComposer\s*\(/,
  /\bChatTextView\s*\(/,
  /\bUITextField\b/,
  /\bUITextView\b/,
  /\.\s*searchable\s*\(/,
  /\bFeedbackSearchModifier\b/,
  /@FocusState\b/,
  /\bLiveQuestionView\s*\(/,
  /\bLiveQueuedReplies\s*\(/,
];

const ALWAYS_INPUT_CAPABLE_CONTAINERS = new Set(["List", "Form", "ChatView", "ChatScroll", "ChatThreadList"]);
const SCROLLABLE_CONTAINER_RE = /\b(ScrollView|List|Form|ChatView|ChatScroll|ChatThreadList)\b/g;

export function normalizeRepoPath(filePath) {
  return filePath.replaceAll("\\", "/").replace(/^\.\//, "");
}

export function isPackageScope(filePath) {
  const normalized = normalizeRepoPath(filePath);
  return normalized.startsWith(PACKAGE_SOURCE_PREFIX) && normalized.endsWith(".swift");
}

export function isSanctionedHelper(filePath) {
  return normalizeRepoPath(filePath) === SANCTIONED_HELPER_PATH;
}

/**
 * Replaces comments and string literal contents with spaces while preserving line breaks and offsets 1:1.
 * Supports nested Swift block comments, single-line comments, triple-quoted strings, and raw strings (#"..."#).
 */
export function stripCommentsAndStrings(source) {
  const chars = Array.from(source);
  const out = new Array(chars.length);
  let i = 0;

  while (i < chars.length) {
    const ch = chars[i];
    const next = chars[i + 1];

    // Single-line comment
    if (ch === "/" && next === "/") {
      while (i < chars.length && chars[i] !== "\n") {
        out[i] = " ";
        i += 1;
      }
      continue;
    }

    // Nested block comment
    if (ch === "/" && next === "*") {
      let depth = 1;
      out[i] = " ";
      out[i + 1] = " ";
      i += 2;
      while (i < chars.length && depth > 0) {
        if (chars[i] === "/" && chars[i + 1] === "*") {
          depth += 1;
          out[i] = " ";
          out[i + 1] = " ";
          i += 2;
        } else if (chars[i] === "*" && chars[i + 1] === "/") {
          depth -= 1;
          out[i] = " ";
          out[i + 1] = " ";
          i += 2;
        } else {
          out[i] = chars[i] === "\n" ? "\n" : " ";
          i += 1;
        }
      }
      continue;
    }

    // Raw or standard string literal: optional leading '#' sequence followed by '"' or '"""'
    let hashCount = 0;
    if (ch === "#") {
      while (i + hashCount < chars.length && chars[i + hashCount] === "#") {
        hashCount += 1;
      }
    }
    if (chars[i + hashCount] === '"') {
      const isMultiline = chars[i + hashCount + 1] === '"' && chars[i + hashCount + 2] === '"';
      const quoteLen = isMultiline ? 3 : 1;
      const openEnd = i + hashCount + quoteLen;
      for (let k = i; k < openEnd; k += 1) {
        out[k] = " ";
      }
      i = openEnd;

      while (i < chars.length) {
        // Handle escape sequence `\` followed by `hashCount` hashes
        if (chars[i] === "\\") {
          let matchesEscHashes = true;
          for (let h = 0; h < hashCount; h += 1) {
            if (chars[i + 1 + h] !== "#") {
              matchesEscHashes = false;
              break;
            }
          }
          if (matchesEscHashes && i + 1 + hashCount < chars.length) {
            const escEnd = i + 2 + hashCount;
            for (let k = i; k < escEnd; k += 1) {
              out[k] = chars[k] === "\n" ? "\n" : " ";
            }
            i = escEnd;
            continue;
          }
        }

        // Check closing delimiter
        let closes = true;
        for (let q = 0; q < quoteLen; q += 1) {
          if (chars[i + q] !== '"') {
            closes = false;
            break;
          }
        }
        if (closes) {
          for (let h = 0; h < hashCount; h += 1) {
            if (chars[i + quoteLen + h] !== "#") {
              closes = false;
              break;
            }
          }
        }
        if (closes) {
          const closeEnd = i + quoteLen + hashCount;
          for (let k = i; k < closeEnd; k += 1) {
            out[k] = " ";
          }
          i = closeEnd;
          break;
        }

        out[i] = chars[i] === "\n" ? "\n" : " ";
        i += 1;
      }
      continue;
    }

    out[i] = ch;
    i += 1;
  }

  return out.join("");
}

function lineNumberAt(text, offset) {
  let line = 1;
  for (let i = 0; i < offset; i += 1) {
    if (text[i] === "\n") line += 1;
  }
  return line;
}

function hasValidOptOut(rawLines, lineNumber) {
  const candidates = [rawLines[lineNumber - 1] ?? "", rawLines[lineNumber - 2] ?? ""];
  return candidates.some((line) => /\/\/\s*keyboard-dismissal-lint:\s*allow\s+\S/.test(line));
}

function findMatchingDelimiter(text, openIndex, openChar, closeChar) {
  let depth = 0;
  for (let i = openIndex; i < text.length; i += 1) {
    if (text[i] === openChar) depth += 1;
    else if (text[i] === closeChar) {
      depth -= 1;
      if (depth === 0) return i;
    }
  }
  return -1;
}

function skipWhitespace(text, index) {
  let i = index;
  while (i < text.length && /\s/.test(text[i])) i += 1;
  return i;
}

function isTypeOrDeclarationContext(stripped, matchStart) {
  const before = stripped.slice(Math.max(0, matchStart - 40), matchStart);
  if (/\.\s*$/.test(before)) return true;
  if (/(?:struct|class|enum|protocol|typealias|extension|func|case)\s+$/.test(before)) return true;
  if (/(?::|->|as[?!]?|is)\s*(?:\[)?\s*$/.test(before)) return true;
  return false;
}

function isHorizontalOnlyScrollView(argsText) {
  return /\.horizontal\b/.test(argsText) && !/\.vertical\b/.test(argsText);
}

/**
 * Finds the enclosing `var ... { ... }` or `func ... { ... }` member block that owns `position`,
 * skipping nested control-flow or SwiftUI container braces (`if`, `else`, `Group`, `VStack`, etc.).
 */
function findEnclosingMemberScope(stripped, position) {
  const stack = [];
  for (let i = 0; i < position; i += 1) {
    if (stripped[i] === "{") {
      stack.push(i);
    } else if (stripped[i] === "}") {
      stack.pop();
    }
  }
  const memberDeclRe =
    /(?:^|\n)\s*(?:@[A-Za-z_][A-Za-z0-9_]*(?:\([^)]*\))?\s*)*(?:(?:public|internal|private|fileprivate|open|static|class|final|nonisolated|mutating|override)\s+)*(?:var|func)\s+[A-Za-z_]/;

  for (let s = stack.length - 1; s >= 0; s -= 1) {
    const openBrace = stack[s];
    const closeBrace = findMatchingDelimiter(stripped, openBrace, "{", "}");
    if (closeBrace === -1) continue;
    // Slice back to the end of the previous sibling/enclosing block so nested `if`/`Group` braces only see their own header.
    const prevBrace = Math.max(stripped.lastIndexOf("{", openBrace - 1), stripped.lastIndexOf("}", openBrace - 1));
    const header = stripped.slice(prevBrace + 1, openBrace);
    if (memberDeclRe.test(header) && !/\b(?:struct|class|enum|extension)\s+[A-Za-z_]/.test(header)) {
      return { start: openBrace, end: closeBrace };
    }
  }
  return null;
}

/**
 * Consumes trailing SwiftUI view modifiers chained immediately after a container expression and returns the
 * chained slice text (e.g. `.listStyle(.plain).feedbackKeyboardDismissal()`).
 */
function extractChainedModifiers(stripped, endOffset) {
  let i = skipWhitespace(stripped, endOffset);
  const start = i;
  while (i < stripped.length && stripped[i] === ".") {
    i += 1;
    while (i < stripped.length && /[A-Za-z0-9_]/.test(stripped[i])) i += 1;
    i = skipWhitespace(stripped, i);
    if (stripped[i] === "(") {
      const closeParen = findMatchingDelimiter(stripped, i, "(", ")");
      if (closeParen === -1) break;
      i = skipWhitespace(stripped, closeParen + 1);
    }
    while (stripped[i] === "{") {
      const closeBrace = findMatchingDelimiter(stripped, i, "{", "}");
      if (closeBrace === -1) break;
      i = skipWhitespace(stripped, closeBrace + 1);
      // Handle trailing multi-closure labels (`label: { ... }`)
      const labelMatch = stripped.slice(i).match(/^[A-Za-z_][A-Za-z0-9_]*\s*:\s*\{/);
      if (labelMatch) {
        i += labelMatch[0].length - 1;
      }
    }
  }
  return stripped.slice(start, i);
}

function checkRawDismissalModifiers(normalizedPath, rawLines, stripped, violations) {
  const rawModifierRe = /\.\s*(scrollDismissesKeyboard|dismissesKeyboard)\s*\(/g;
  for (const match of stripped.matchAll(rawModifierRe)) {
    const line = lineNumberAt(stripped, match.index);
    if (hasValidOptOut(rawLines, line)) continue;
    violations.push({
      file: normalizedPath,
      line,
      rule: "raw-scroll-dismisses-keyboard",
      message: `Use .feedbackKeyboardDismissal() instead of raw .${match[1]}(...) outside ${SANCTIONED_HELPER_PATH}.`,
    });
  }

  const rawUIKitRe = /\bresignFirstResponder\b|\.\s*endEditing\s*\(/g;
  for (const match of stripped.matchAll(rawUIKitRe)) {
    const line = lineNumberAt(stripped, match.index);
    if (hasValidOptOut(rawLines, line)) continue;
    violations.push({
      file: normalizedPath,
      line,
      rule: "raw-keyboard-dismiss-action",
      message: `Route keyboard dismissal through .feedbackKeyboardDismissal() instead of raw UIKit dismissal outside ${SANCTIONED_HELPER_PATH}.`,
    });
  }

  const tapGestureRe = /\.\s*onTapGesture\b/g;
  for (const match of stripped.matchAll(tapGestureRe)) {
    let cursor = skipWhitespace(stripped, match.index + match[0].length);
    if (stripped[cursor] === "(") {
      const closeParen = findMatchingDelimiter(stripped, cursor, "(", ")");
      if (closeParen === -1) continue;
      const parenText = stripped.slice(cursor, closeParen + 1);
      if (/(?:dismissKeyboard|resignFirstResponder|endEditing)/.test(parenText)) {
        const line = lineNumberAt(stripped, match.index);
        if (!hasValidOptOut(rawLines, line)) {
          violations.push({
            file: normalizedPath,
            line,
            rule: "raw-keyboard-dismiss-action",
            message: `Use .feedbackKeyboardDismissal() instead of .onTapGesture keyboard dismissal outside ${SANCTIONED_HELPER_PATH}.`,
          });
        }
        continue;
      }
      cursor = skipWhitespace(stripped, closeParen + 1);
    }
    if (stripped[cursor] === "{") {
      const closeBrace = findMatchingDelimiter(stripped, cursor, "{", "}");
      if (closeBrace === -1) continue;
      const body = stripped.slice(cursor, closeBrace + 1);
      if (
        /\b(?:dismissKeyboard|resignFirstResponder|endEditing)\b|\b(?:isFocused|isWriting|focused|searchFocused|focus)\s*=\s*false\b/.test(
          body,
        )
      ) {
        const line = lineNumberAt(stripped, match.index);
        if (!hasValidOptOut(rawLines, line)) {
          violations.push({
            file: normalizedPath,
            line,
            rule: "raw-keyboard-dismiss-action",
            message: `Use .feedbackKeyboardDismissal() instead of naive .onTapGesture keyboard dismissal outside ${SANCTIONED_HELPER_PATH}.`,
          });
        }
      }
    }
  }
}

function checkScrollableContainers(normalizedPath, rawLines, stripped, violations) {
  const fileHasTextInput = TEXT_INPUT_INDICATORS.some((re) => re.test(stripped));

  for (const match of stripped.matchAll(SCROLLABLE_CONTAINER_RE)) {
    const container = match[1];
    const startOffset = match.index;
    if (isTypeOrDeclarationContext(stripped, startOffset)) continue;

    let cursor = skipWhitespace(stripped, startOffset + container.length);
    if (stripped[cursor] !== "(" && stripped[cursor] !== "{") continue;

    let argsText = "";
    if (stripped[cursor] === "(") {
      const closeParen = findMatchingDelimiter(stripped, cursor, "(", ")");
      if (closeParen === -1) continue;
      argsText = stripped.slice(cursor + 1, closeParen);
      cursor = skipWhitespace(stripped, closeParen + 1);
    }

    if (container === "ScrollView" && isHorizontalOnlyScrollView(argsText)) {
      continue;
    }

    let containerEnd = cursor;
    if (stripped[cursor] === "{") {
      const closeBrace = findMatchingDelimiter(stripped, cursor, "{", "}");
      if (closeBrace === -1) continue;
      containerEnd = closeBrace + 1;
    }

    const canHostTextInput = ALWAYS_INPUT_CAPABLE_CONTAINERS.has(container) || fileHasTextInput;
    if (!canHostTextInput) continue;

    const line = lineNumberAt(stripped, startOffset);
    if (hasValidOptOut(rawLines, line)) continue;

    const chained = extractChainedModifiers(stripped, containerEnd);
    if (/\.\s*feedbackKeyboardDismissal\s*\(\s*\)/.test(chained)) continue;

    const scope = findEnclosingMemberScope(stripped, startOffset);
    if (scope) {
      const scopeText = stripped.slice(scope.start, scope.end + 1);
      if (/\.\s*feedbackKeyboardDismissal\s*\(\s*\)/.test(scopeText)) {
        continue;
      }
    }

    violations.push({
      file: normalizedPath,
      line,
      rule: "missing-keyboard-dismissal",
      message: `${container} can host text input and must apply .feedbackKeyboardDismissal() (or document why not with "// keyboard-dismissal-lint: allow <reason>").`,
    });
  }
}

export function lintSource(filePath, source) {
  const normalizedPath = normalizeRepoPath(filePath);
  if (!isPackageScope(normalizedPath) || isSanctionedHelper(normalizedPath)) {
    return [];
  }

  const rawLines = source.split("\n");
  const stripped = stripCommentsAndStrings(source);
  const violations = [];

  checkRawDismissalModifiers(normalizedPath, rawLines, stripped, violations);
  checkScrollableContainers(normalizedPath, rawLines, stripped, violations);

  return violations.sort((a, b) => a.line - b.line || a.rule.localeCompare(b.rule));
}

function collectSwiftFiles(rootDir, relativeDir) {
  const absoluteDir = path.join(rootDir, relativeDir);
  if (!fs.existsSync(absoluteDir)) return [];
  const files = [];
  for (const entry of fs.readdirSync(absoluteDir, { withFileTypes: true })) {
    const rel = path.posix.join(relativeDir, entry.name);
    if (entry.isDirectory()) {
      files.push(...collectSwiftFiles(rootDir, rel));
    } else if (entry.isFile() && entry.name.endsWith(".swift")) {
      files.push(rel);
    }
  }
  return files.sort();
}

export function lintRepository(rootDir) {
  const files = collectSwiftFiles(rootDir, "Sources/FeedbackKit");
  const violations = [];
  for (const relPath of files) {
    const content = fs.readFileSync(path.join(rootDir, relPath), "utf8");
    violations.push(...lintSource(relPath, content));
  }
  return { filesScanned: files.length, violations };
}

function main() {
  const scriptDir = path.dirname(fileURLToPath(import.meta.url));
  const repoRoot = process.argv[2] ? path.resolve(process.argv[2]) : path.resolve(scriptDir, "..");
  const { filesScanned, violations } = lintRepository(repoRoot);
  if (violations.length === 0) {
    console.log(`keyboard-dismissal-lint: OK (${filesScanned} Swift files checked, 0 violations)`);
    return;
  }
  for (const v of violations) {
    console.error(`${v.file}:${v.line}: error: [${v.rule}] ${v.message}`);
  }
  process.exitCode = 1;
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  main();
}
