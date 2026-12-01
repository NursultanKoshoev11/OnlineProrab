#!/usr/bin/env node
// Stamps the built stylesheet's content hash into every page that links it.
//
// The pages asked for `styles.css?v=20261116-brand-icon-80`, a string nobody
// ever changed, while nginx serves the file with `max-age=3600`. A visitor who
// had been on the site within the hour got the new HTML and the hour-old CSS,
// so a section added in that release rendered with no styles at all — which is
// exactly what happened on 1 December.
//
// Deriving the query from the file's hash makes the URL change whenever, and
// only when, the stylesheet changes. Run with --check to fail instead of
// writing, which is what CI does.

import { createHash } from "node:crypto";
import { readFile, writeFile } from "node:fs/promises";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const root = join(dirname(fileURLToPath(import.meta.url)), "..");

// Every page that links the shared stylesheet.
const PAGES = [
  "index.html",
  "privacy/index.html",
  "terms/index.html",
  "support/index.html",
  "account-deletion/index.html",
  "offer/index.html",
  "refund/index.html",
  "contacts/index.html",
];

const STYLESHEET = "styles.css";
const LINK = /styles\.css\?v=[^"']*/g;

async function main() {
  const check = process.argv.includes("--check");
  const css = await readFile(join(root, STYLESHEET));
  const stamp = createHash("sha256").update(css).digest("hex").slice(0, 12);
  const expected = `${STYLESHEET}?v=${stamp}`;

  const stale = [];
  for (const page of PAGES) {
    const path = join(root, page);
    const html = await readFile(path, "utf8");
    const matches = html.match(LINK);
    if (!matches) {
      throw new Error(`${page} does not link ${STYLESHEET}`);
    }
    const updated = html.replace(LINK, expected);
    if (updated === html) continue;
    stale.push(page);
    if (!check) await writeFile(path, updated);
  }

  if (check && stale.length > 0) {
    console.error(
      `These pages ask for a stylesheet version that is not the built one ` +
        `(${expected}):\n  ${stale.join("\n  ")}\n` +
        `Run "npm run build" and commit the result, or visitors with a cached ` +
        `stylesheet will see the new markup unstyled.`,
    );
    process.exit(1);
  }
  console.log(
    stale.length === 0
      ? `stylesheet stamp is current (${stamp})`
      : `stamped ${stale.length} page(s) with ${stamp}`,
  );
}

main().catch((error) => {
  console.error(error.message);
  process.exit(1);
});
