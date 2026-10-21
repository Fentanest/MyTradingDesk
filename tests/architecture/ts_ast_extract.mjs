/** Extract syntax nodes from TypeScript function bodies for architecture tests. */
import { readFileSync } from "node:fs";
import { createRequire } from "node:module";
import { resolve } from "node:path";
import { fileURLToPath } from "node:url";

const require = createRequire(import.meta.url);
const repositoryRoot = resolve(fileURLToPath(new URL("../..", import.meta.url)));
const ts = require(resolve(
  repositoryRoot,
  "apps/open-trading-api/strategy_builder/frontend/node_modules/typescript/lib/typescript.js",
));

if (process.argv.length !== 3) {
  throw new Error("usage: node ts_ast_extract.mjs <source.ts>");
}

const jsx = process.argv[2] === "--jsx";
const templates = process.argv[2] === "--templates";
const fromStdin = jsx || templates;
const filename = fromStdin ? "contract.tsx" : process.argv[2];
const source = ts.createSourceFile(
  filename,
  readFileSync(fromStdin ? 0 : filename, "utf8"),
  ts.ScriptTarget.Latest,
  true,
  fromStdin ? ts.ScriptKind.TSX : ts.ScriptKind.TS,
);
if (source.parseDiagnostics.length > 0) {
  throw new Error(source.parseDiagnostics.map((diagnostic) =>
    ts.flattenDiagnosticMessageText(diagnostic.messageText, "\n")
  ).join("\n"));
}

// One write at the end and a natural exit: process.exit() right after writing to
// a pipe drops whatever Node has not flushed yet (seen as 8 KiB/16 KiB truncated
// JSON when the output exceeds the pipe buffer).
let output;
if (templates) {
  const values = [];
  function visit(node) {
    if (ts.isTemplateExpression(node)) {
      values.push({
        head: node.head.text,
        spans: node.templateSpans.map(span => ({
          expression: span.expression.getText(source),
          literal: span.literal.text,
        })),
      });
    }
    ts.forEachChild(node, visit);
  }
  visit(source);
  output = values;
} else if (jsx) {
  const elements = [];
  function visit(node) {
    if (ts.isJsxOpeningElement(node) || ts.isJsxSelfClosingElement(node)) {
      const attributes = {};
      for (const attribute of node.attributes.properties) {
        if (!ts.isJsxAttribute(attribute)) continue;
        const name = attribute.name.getText(source);
        // Duplicates and spreads can overwrite props: never silently approve
        // an earlier value when a later attribute can replace it.
        if (Object.hasOwn(attributes, name)) throw new Error(`duplicate JSX prop: ${name}`);
        const value = attribute.initializer;
        attributes[name] = !value ? { kind: "boolean", text: "true" }
          : ts.isStringLiteral(value) ? { kind: "string", text: value.text }
          : { kind: "expression", text: value.expression?.getText(source) ?? "" };
      }
      elements.push({
        tag: node.tagName.getText(source),
        attributes,
        spreads: node.attributes.properties.some(ts.isJsxSpreadAttribute),
      });
    }
    ts.forEachChild(node, visit);
  }
  visit(source);
  output = elements;
} else {
  const functions = {};
  for (const statement of source.statements) {
    if (!ts.isFunctionDeclaration(statement) || !statement.name || !statement.body) continue;
    const name = statement.name.text;
    if (Object.hasOwn(functions, name)) throw new Error(`duplicate function body: ${name}`);
    const calls = [];
    const deletes = [];
    function visit(node) {
      if (ts.isCallExpression(node)) calls.push(node.expression.getText(source));
      if (ts.isDeleteExpression(node)) deletes.push(node.expression.getText(source));
      ts.forEachChild(node, visit);
    }
    visit(statement.body);
    functions[name] = { calls, deletes };
  }
  output = { functions };
}
process.stdout.write(JSON.stringify(output) + "\n");
