//! Owns a temporary fixture for the lifetime of a test.
use std::{
    fs,
    io::ErrorKind,
    os::unix::fs::DirBuilderExt,
    path::{Path, PathBuf},
    sync::atomic::{AtomicU64, Ordering},
};

pub(crate) struct TestTempDir(PathBuf);

impl TestTempDir {
    pub(crate) fn new(label: &str) -> Self {
        static NEXT: AtomicU64 = AtomicU64::new(0);
        loop {
            let id = NEXT.fetch_add(1, Ordering::Relaxed);
            let path = std::env::temp_dir().join(format!("{label}-{}-{id}", std::process::id()));
            match fs::DirBuilder::new().mode(0o700).create(&path) {
                Ok(()) => return Self(path),
                // A previous test process may have used this PID.
                Err(err) if err.kind() == ErrorKind::AlreadyExists => continue,
                Err(err) => panic!("create fixture directory {}: {err}", path.display()),
            }
        }
    }

    pub(crate) fn path(&self) -> &Path {
        &self.0
    }
}

impl Drop for TestTempDir {
    fn drop(&mut self) {
        if let Err(err) = fs::remove_dir_all(&self.0) {
            if err.kind() != ErrorKind::NotFound {
                eprintln!("remove fixture directory {}: {err}", self.0.display());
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
