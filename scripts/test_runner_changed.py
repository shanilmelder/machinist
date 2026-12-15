"""Tests for runner-changed.sh, which decides whether publish-image.yml builds
the runner images again or tags the ones it has with the new version.

Each test runs the script in a temporary git repository, with the runner's
package directories given in RUNNER_PACKAGE_DIRS, so no Go toolchain is needed.
"""

import os
import pathlib
import subprocess
import tempfile
import unittest

SCRIPT = pathlib.Path(__file__).resolve().parent / "runner-changed.sh"

RUNNER_PACKAGES = "\n".join([
    "cmd/machinist",
    "internal/cli",
    "internal/runner",
    "internal/harness",
    "internal/protocol",
])


class RunnerChangedTest(unittest.TestCase):
    def setUp(self):
        self.repo = pathlib.Path(tempfile.mkdtemp())
        self.git("init", "-q", "-b", "main")
        self.git("config", "user.email", "test@example.com")
        self.git("config", "user.name", "test")
        for path in ["internal/runner/run.go", "internal/controlplane/server.go", "README.md"]:
            self.write(path, "package x\n")
        self.base = self.commit("base")

    def git(self, *args):
        return subprocess.run(["git", *args], cwd=self.repo, check=True, capture_output=True, text=True).stdout.strip()

    def write(self, path, body):
        target = self.repo / path
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_text(body)

    def commit(self, message):
        self.git("add", "-A")
        self.git("commit", "-q", "--allow-empty", "-m", message)
        return self.git("rev-parse", "HEAD")

    def changed(self, base=None, packages=RUNNER_PACKAGES):
        env = {**os.environ, "RUNNER_PACKAGE_DIRS": packages}
        result = subprocess.run(["bash", str(SCRIPT), base or self.base], cwd=self.repo, env=env, check=True, capture_output=True, text=True)
        return result.stdout.strip()

    def test_a_control_plane_change_leaves_the_runner(self):
        self.write("internal/controlplane/server.go", "package x // changed\n")
        self.write("internal/controlplane/web/src/app.jsx", "export {}\n")
        self.write("compose.yaml", "services: {}\n")
        self.commit("control plane")
        self.assertEqual(self.changed(), "false")

    def test_a_runner_package_change_builds_the_runner(self):
        self.write("internal/runner/run.go", "package x // changed\n")
        self.commit("runner")
        self.assertEqual(self.changed(), "true")

    def test_a_file_a_runner_package_embeds_builds_the_runner(self):
        self.write("internal/harness/templates/claude.json", "{}\n")
        self.commit("embedded")
        self.assertEqual(self.changed(), "true")

    def test_a_package_that_only_starts_with_a_runner_packages_name_does_not(self):
        self.write("internal/runnerx/x.go", "package x\n")
        self.commit("other package")
        self.assertEqual(self.changed(), "false")

    def test_tests_and_documentation_leave_the_runner(self):
        self.write("internal/runner/run_test.go", "package x\n")
        self.write("internal/runner/testdata/case.json", "{}\n")
        self.write("internal/runner/README.md", "# runner\n")
        self.write("docs/runners.md", "# Runners\n")
        self.commit("tests and docs")
        self.assertEqual(self.changed(), "false")

    def test_the_build_files_build_the_runner(self):
        for path in ["deploy/docker/Dockerfile", "go.mod", "go.sum", ".github/workflows/publish-image.yml"]:
            with self.subTest(path=path):
                base = self.git("rev-parse", "HEAD")
                self.write(path, f"changed {path}\n")
                self.commit(path)
                self.assertEqual(self.changed(base), "true")

    def test_a_deleted_runner_file_builds_the_runner(self):
        (self.repo / "internal/runner/run.go").unlink()
        self.commit("delete")
        self.assertEqual(self.changed(), "true")

    def test_every_commit_since_the_runner_was_built_counts(self):
        self.write("internal/runner/run.go", "package x // changed\n")
        self.commit("runner, published only as the control plane by mistake")
        self.write("internal/controlplane/server.go", "package x // changed\n")
        self.commit("control plane")
        self.assertEqual(self.changed(), "true")

    def test_an_unknown_base_builds_the_runner(self):
        self.assertEqual(self.changed("0123456789abcdef0123456789abcdef01234567"), "true")
        self.assertEqual(self.changed("not-a-commit"), "true")

    def test_the_module_root_never_matches_every_file(self):
        self.write("internal/controlplane/server.go", "package x // changed\n")
        self.commit("control plane")
        self.assertEqual(self.changed(packages=".\n" + RUNNER_PACKAGES), "false")


if __name__ == "__main__":
    unittest.main()
