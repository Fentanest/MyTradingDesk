//! Structure guard for the K2-3f boundary: `history_cache` may reach the chart
//! route's pure `desk`/`params` modules, never the route root or its adapter,
//! render, seed or receipt modules. Reverting one call path makes this fail.

use std::path::{Path, PathBuf};

fn walk(dir: &Path, out: &mut Vec<PathBuf>) {
    for entry in std::fs::read_dir(dir).expect("read history_cache source dir") {
        let path = entry.expect("history_cache dir entry").path();
        if path.is_dir() {
            walk(&path, out);
        } else if path.extension().and_then(|ext| ext.to_str()) == Some("rs") {
            out.push(path);
        }
    }
}

fn is_test_source(rel: &Path) -> bool {
    rel.components().any(|part| part.as_os_str() == "tests")
        || rel.file_name().is_some_and(|name| name == "tests.rs")
}

#[test]
fn history_cache_reaches_only_desk_and_params_of_the_chart_route() {
    let root = Path::new(env!("CARGO_MANIFEST_DIR")).join("src/history_cache");
    let mut files = Vec::new();
    walk(&root, &mut files);
    assert!(files.len() > 5, "history_cache source scan found too few files");

    let mut refs = 0usize;
    for path in files {
        let rel = path.strip_prefix(&root).expect("history_cache relative path");
        if is_test_source(rel) {
            continue;
        }
        let source = std::fs::read_to_string(&path).expect("read history_cache source");
        for (lineno, line) in source.lines().enumerate() {
            let mut rest = line;
            while let Some(pos) = rest.find("ls_overseas_chart::") {
                let tail = &rest[pos + "ls_overseas_chart::".len()..];
                assert!(
                    tail.starts_with("desk::") || tail.starts_with("params::"),
                    "{}:{} reaches the chart route root: {line}",
                    rel.display(),
                    lineno + 1,
                );
                refs += 1;
                rest = tail;
            }
        }
    }
    // The scan itself must see the boundary calls; otherwise a path/glob change
    // could make the assertion vacuously pass.
    assert!(
        refs >= 9,
        "expected the desk/params boundary references, found {refs}"
    );
}
