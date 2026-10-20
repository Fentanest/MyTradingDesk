"""SW-P24: nested environment selection and a simple-branch control."""
import importlib.util
from pathlib import Path
import sys


ROOT = Path(__file__).resolve().parents[2]
API_ROOT = ROOT / "apps/open-trading-api"
SPEC = importlib.util.spec_from_file_location("sw_p24_registry", API_ROOT / "tools/build_tr_registry.py")
registry = importlib.util.module_from_spec(SPEC)
sys.modules[SPEC.name] = registry
SPEC.loader.exec_module(registry)


def test_nested_environment_branches_and_recent_period_override() -> None:
    source_path = API_ROOT / "examples_llm/domestic_stock/inquire_daily_ccld/inquire_daily_ccld.py"
    assert registry.infer_tr_ids(source_path.read_text(encoding="utf-8"), "GET") == {
        "real": "CTSC9215R", "paper": "VTSC9215R", "paper_inferred": False,
    }
    parsed = registry.parse_example(source_path)
    entry = registry.apply_override(parsed.payload, registry.load_overrides(registry.DEFAULT_OVERRIDES)[parsed.key])
    assert entry["tr_id"] == {
        "real": "TTTC0081R", "paper": "VTTC0081R", "paper_inferred": False,
    }
    assert entry["routing"]["tr_id_matrix"] == {
        "inner": {"real": "TTTC0081R", "paper": "VTTC0081R"},
        "before": {"real": "CTSC9215R", "paper": "VTSC9215R"},
    }
    assert entry["routing"]["dynamic_tr_id"] is False


def test_simple_environment_branches() -> None:
    source = '''
if env_dv == "real":
    tr_id = "TTTC8434R"
elif env_dv == "demo":
    tr_id = "VTTC8434R"
'''
    assert registry.infer_tr_ids(source, "GET") == {
        "real": "TTTC8434R", "paper": "VTTC8434R", "paper_inferred": False,
    }
