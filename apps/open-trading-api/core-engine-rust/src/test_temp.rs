//! Owns a temporary fixture for the lifetime of a test.
use std::collections::BTreeMap;
use std::fs;
use std::io::ErrorKind;
use std::ops::Deref;
use std::os::unix::fs::DirBuilderExt;
use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::OnceLock;

static NEXT: AtomicU64 = AtomicU64::new(0);

/// Per-process random token so a fixture path cannot collide with a stale
/// directory from a recycled PID or be matched by another job's broad `/tmp`
/// label cleanup. The leading dot also keeps `/tmp/*` shell globs away.
fn process_token() -> u64 {
    static TOKEN: OnceLock<u64> = OnceLock::new();
    *TOKEN.get_or_init(|| {
        let mut bytes = [0u8; 8];
        let read = unsafe { libc::getrandom(bytes.as_mut_ptr().cast(), bytes.len(), 0) };
        if read == bytes.len() as isize {
            u64::from_ne_bytes(bytes)
        } else {
            let nanos = std::time::SystemTime::now()
                .duration_since(std::time::UNIX_EPOCH)
                .map_or(0, |duration| duration.as_nanos() as u64);
            (u64::from(std::process::id()) << 32) ^ nanos
        }
    })
}

/// Shared isolated path for test data roots created outside `TestTempDir`.
pub(crate) fn unique_path(label: &str) -> PathBuf {
    assert_eq!(
        Path::new(label).file_name(),
        Some(std::ffi::OsStr::new(label))
    );
    let id = NEXT.fetch_add(1, Ordering::Relaxed);
    std::env::temp_dir().join(format!(
        ".mtd-{:016x}-{label}-{}-{id}",
        process_token(),
        std::process::id()
    ))
}

/// Ordered relative path -> bytes snapshot of every regular file under `root`.
pub(crate) fn dir_tree_bytes(root: &Path) -> BTreeMap<PathBuf, Vec<u8>> {
    fn walk(root: &Path, at: &Path, out: &mut BTreeMap<PathBuf, Vec<u8>>) {
        let Ok(entries) = fs::read_dir(at) else {
            return;
        };
        let mut entries = entries
            .filter_map(std::result::Result::ok)
            .collect::<Vec<_>>();
        entries.sort_by_key(fs::DirEntry::path);
        for entry in entries {
            let path = entry.path();
            if path.is_dir() {
                walk(root, &path, out);
            } else if path.is_file() {
                out.insert(
                    path.strip_prefix(root).unwrap().to_path_buf(),
                    fs::read(path).unwrap(),
                );
            }
        }
    }
    let mut out = BTreeMap::new();
    walk(root, root, &mut out);
    out
}

pub(crate) struct TestTempDir(PathBuf);

impl TestTempDir {
    pub(crate) fn new(label: &str) -> Self {
        assert_eq!(
            Path::new(label).file_name(),
            Some(std::ffi::OsStr::new(label))
        );
        loop {
            let path = unique_path(label);
            match fs::DirBuilder::new().mode(0o700).create(&path) {
                Ok(()) => return Self(path),
                Err(error) if error.kind() == ErrorKind::AlreadyExists => continue,
                Err(error) => panic!("cannot create test directory {}: {error}", path.display()),
            }
        }
    }

    pub(crate) fn path(&self) -> &Path {
        &self.0
    }

    pub(crate) fn as_str(&self) -> &str {
        self.to_str().expect("test fixture path must be UTF-8")
    }
}

impl Deref for TestTempDir {
    type Target = Path;

    fn deref(&self) -> &Path {
        &self.0
    }
}

impl AsRef<Path> for TestTempDir {
    fn as_ref(&self) -> &Path {
        self
    }
}

impl Drop for TestTempDir {
    fn drop(&mut self) {
        if let Err(error) = fs::remove_dir_all(&self.0) {
            if error.kind() != ErrorKind::NotFound {
                eprintln!("cannot remove test directory {}: {error}", self.display());
            }
        }
    }
}

#[test]
fn removes_its_directory_on_normal_exit() {
    let path;
    {
        let dir = TestTempDir::new("core-test-temp");
        path = dir.path().to_path_buf();
        fs::write(path.join("fixture"), "test").unwrap();
    }
    assert!(!path.exists());
}

#[test]
fn removes_its_directory_during_unwind() {
    let mut path = None;
    let result = std::panic::catch_unwind(std::panic::AssertUnwindSafe(|| {
        let dir = TestTempDir::new("core-test-temp");
        fs::create_dir(dir.path().join("child")).unwrap();
        path = Some(dir.path().to_path_buf());
        panic!("fixture panic");
    }));
    assert!(result.is_err());
    assert!(!path.unwrap().exists());
}

#[test]
fn concurrent_guards_do_not_share_or_remove_sibling_directories() {
    use std::sync::{mpsc, Barrier};

    let barrier = &Barrier::new(2);
    let (sender, receiver) = mpsc::channel();
    let (dropped, removal) = mpsc::channel();
    std::thread::scope(move |scope| {
        let worker = scope.spawn(move || {
            barrier.wait();
            let dir = TestTempDir::new("core-test-temp");
            sender.send(dir.path().to_path_buf()).unwrap();
            removal.recv().unwrap();
            assert!(dir.path().is_dir());
            dir
        });
        barrier.wait();
        let dir = TestTempDir::new("core-test-temp");
        let sibling = receiver.recv().unwrap();
        let own = dir.path().to_path_buf();
        drop(dir);
        dropped.send(()).unwrap();
        let sibling_guard = worker.join().unwrap();
        assert_ne!(own, sibling);
        assert!(!own.exists());
        assert!(sibling_guard.path().is_dir());
    });
}

#[test]
fn dir_tree_bytes_lists_relative_files_in_order() {
    let dir = TestTempDir::new("core-test-temp-tree");
    fs::create_dir_all(dir.path().join("nested")).unwrap();
    fs::write(dir.path().join("b.txt"), b"b").unwrap();
    fs::write(dir.path().join("nested/a.txt"), b"a").unwrap();
    let files = dir_tree_bytes(dir.path());
    let keys: Vec<_> = files.keys().map(|p| p.to_string_lossy().into_owned()).collect();
    assert_eq!(keys, vec!["b.txt", "nested/a.txt"]);
    assert_eq!(files[Path::new("nested/a.txt")], b"a");
}
