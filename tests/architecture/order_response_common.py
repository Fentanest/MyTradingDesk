"""C1: response semantics belong to one module per language, not adapters/layers."""
from pathlib import Path
import json
import re

ROOT = Path(__file__).resolve().parents[2]
API = ROOT / 'apps/open-trading-api'


def function_body(source, signature):
    start = source.index(signature)
    opening = source.index('{', start)
    depth = 1
    end = opening + 1
    while depth:
        depth += (source[end] == '{') - (source[end] == '}')
        end += 1
    return source[opening:end]


def test_one_provider_independent_response_decision_per_language():
    go = (API / 'order-guard-go/order_response.go').read_text()
    rust = (API / 'core-engine-rust/src/order_response.rs').read_text()
    assert len(re.findall(r'func DecideOrderResponse\(', go)) == 1
    assert len(re.findall(r'fn decide\(', rust)) == 1
    for body in (function_body(go, 'func DecideOrderResponse('), function_body(rust, 'fn decide(')):
        for provider in ('"ls"', '"kis"', '"kiwoom"', '"toss"', '"kr"', '"us"'):
            assert provider not in body
    assert 'order-response-contract.json' in go and 'order-response-contract.json' in rust
    assert 'fixtures/order-response-outcomes.json' in (API / 'order-guard-go/order_response_test.go').read_text()
    assert 'fixtures/order-response-outcomes.json' in rust
    contract = json.loads((API / 'contracts/order-response-contract.json').read_text())
    assert {p['provider'] for p in contract['profiles']} == {'ls', 'kis', 'kiwoom', 'toss'}
    vectors = json.loads((API / 'contracts/fixtures/order-response-outcomes.json').read_text())['cases']
    assert len(vectors) == 146
    assert {v['provider'] for v in vectors} == {'ls', 'kis', 'kiwoom', 'toss'}


def test_order_layers_consume_common_results_instead_of_local_code_predicates():
    core = API / 'core-engine-rust/src'
    assert 'fn kis_response_outcome(' not in (core / 'n18_order_guard.rs').read_text()
    assert 'fn ensure_kis_success(' not in (core / 'kis_rest.rs').read_text()
    supervised = (core / 'n18_supervised.rs').read_text()
    assert 'fn unproven_order_response(' not in supervised
    assert '["rt_cd"]' not in supervised and '["msg_cd"]' not in supervised
    kiwoom = (API / 'api-gateway-go/kiwoom/n18_supervised.go').read_text()
    assert 'parseKiwoomReturnCode(' not in kiwoom
    assert 'result.Outcome =' not in kiwoom
    gateway_ls = (API / 'api-gateway-go/ls/client.go').read_text()
    assert 'LSOrderResponse(' not in gateway_ls
    evidence = function_body((API / 'order-guard-go/evidence.go').read_text(), 'func (a *EvidenceAttempt) Finish(')
    assert evidence.count('ClassifyOrderResponse(') == 1
    assert 'Provider == "' not in evidence
    sender = function_body((API / 'ls-coordinator/egress.go').read_text(), 'func (e *Egress) executeOwned(')
    assert sender.count('ClassifyOrderResponse(') == 1
    assert 'LSOrderResponse(' not in sender


def test_documented_response_aliases_do_not_relax_control_json():
    go_json = (API / 'order-guard-go/json.go').read_text()
    rust_json = (API / 'core-engine-rust/src/n18_order_guard.rs').read_text()
    assert 'return strictJSONKeys(raw, true)' in function_body(go_json, 'func StrictJSON(')
    assert 'StrictValue<false>' in function_body(rust_json, 'pub(crate) fn strict_json(')
    assert 'StrictValue<true>' in function_body(rust_json, 'pub(crate) fn strict_response_json(')
    for path in (API / 'order-guard-go').glob('*.go'):
        if not path.name.endswith('_test.go') and 'strictJSONKeys(raw, false)' in path.read_text():
            assert path.name == 'order_response.go'
    for path in (API / 'core-engine-rust/src').rglob('*.rs'):
        if '::strict_response_json(' in path.read_text():
            assert path.name == 'order_response.rs'


def test_gateway_order_exit_has_no_sentence_outcome_classifier():
    handlers = API / 'api-gateway-go/handlers'
    broker = (handlers / 'broker.go').read_text()
    mutation = (handlers / 'mutation_contract.go').read_text()
    errors = (handlers / 'mutation_error.go').read_text()
    for old in ('brokerRejectionPattern', 'brokerHTTPFailurePattern', 'func classifyMutation(', 'mutationUpstreamStatusPattern'):
        assert old not in broker + mutation + errors
    body = function_body(broker, 'func brokerOrderFailure(')
    assert 'FindStringSubmatch' not in body and 'err.Error()' not in body
    assert 'ResponseError' in body and 'DecideOrderResponse' in body
    assert 'classifyMutation(' not in mutation
    panel = (API / 'strategy_builder/frontend/src/components/markets/shared/desk/DeskTradePanel.tsx').read_text()
    order_error = function_body(panel, 'function orderMutationError(')
    for old in ('legacyRejection', 'plainRejection', 'connection refused', '.test('):
        assert old not in order_error
