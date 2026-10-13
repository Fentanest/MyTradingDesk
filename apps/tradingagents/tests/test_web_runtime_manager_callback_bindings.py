from __future__ import annotations

from tradingagents.web.runtime_manager_bindings import bind_runtime_manager_callbacks


def test_runtime_manager_bindings_attach_state_service_callbacks():
    class DummyManager:
        def _persist_run_snapshot(self, _run):
            return None

    manager = DummyManager()
    bind_runtime_manager_callbacks(manager)

    assert manager._update_live_section_docx.__name__ == "update_runtime_section_docx"
    assert manager._update_live_agent_docx.__name__ == "update_runtime_agent_docx"
    assert manager._ensure_section_docx_files.__name__ == "ensure_runtime_section_docx_files"
    assert manager._ensure_agent_docx_files.__name__ == "ensure_runtime_agent_docx_files"
    assert manager._append_message.func.__name__ == "append_runtime_message"
    assert manager._append_message.keywords["persist_run_snapshot_fn"] == manager._persist_run_snapshot
    assert manager._update_agent_status.func.__name__ == "update_runtime_agent_status"
    assert manager._update_report_section.func.__name__ == "update_runtime_report_section"
    assert manager._update_individual_report.func.__name__ == "update_runtime_individual_report"
    assert manager._process_chunk.func.__name__ == "process_runtime_chunk"
    assert manager._serialize_run.__name__ == "serialize_runtime_run"
