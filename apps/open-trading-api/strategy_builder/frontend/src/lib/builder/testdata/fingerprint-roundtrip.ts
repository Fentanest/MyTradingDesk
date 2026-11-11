// Rust fingerprint interoperability input: execute the real importer and saver.
import fs from "node:fs";
import path from "node:path";
import yaml from "js-yaml";
import { parseYamlToBuilderState } from "../yamlImporter";
import { buildYamlStrategy } from "../yamlSerializer";
const root = path.resolve(process.cwd(), "../../../../contracts/strategy/fixtures");
const rows = ["F01-basic-roundtrip", "F04-indicator-references", "F08-legacy-stage"].map(id => {
  const text = fs.readFileSync(path.join(root, `${id}.kis.yaml`), "utf8");
  const state = parseYamlToBuilderState(text).state;
  return { id, state, saved: buildYamlStrategy(state) };
});
const f19 = JSON.parse(fs.readFileSync(path.join(root, "F19-duplicate-fingerprint.json"), "utf8"));
for (const [id, document] of Object.entries(f19.documents)) {
  const state = parseYamlToBuilderState(yaml.dump(document)).state;
  rows.push({ id, state, saved: buildYamlStrategy(state) });
}
process.stdout.write(JSON.stringify(rows));
