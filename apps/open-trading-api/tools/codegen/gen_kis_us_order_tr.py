#!/usr/bin/env python3
"""Copy the registry's explicit US TR matrix into both isolated language builds."""
import json
import sys
from pathlib import Path

ROOT=Path(__file__).resolve().parents[2]
OUTPUTS=[ROOT/'api-gateway-go/handlers/generated_kis_us_order_tr.json', ROOT/'core-engine-rust/src/generated_kis_us_order_tr.json']
def main():
    if sys.argv[1:] not in [[],['--check']]:raise SystemExit('usage: gen_kis_us_order_tr.py [--check]')
    registry=json.loads((ROOT/'tr_registry.json').read_text())['entries']
    matrix={}
    for key in ['overseas_stock.order','overseas_stock.daytime_order']:
        entry=registry[key];rows=entry['routing']['tr_id_matrix']['us']
        assert set(rows)=={'buy','sell'}
        for side,row in rows.items():
            assert set(row)=={'real','paper'} and isinstance(row['real'],str) and row['real'] and isinstance(row['paper'],str)  # paper '' = KIS has no paper TR
        matrix[entry['api_url']]=rows
    raw=(json.dumps(matrix,indent=2)+'\n').encode()
    check='--check' in sys.argv
    for path in OUTPUTS:
        if check:
            if not path.is_file() or path.read_bytes()!=raw:raise SystemExit('US TR mirror mismatch: '+str(path.relative_to(ROOT)))
        else:path.write_bytes(raw)
    print('KIS US TR matrix: explicit registry rows=4 mirrors=2 check='+str(check))
if __name__=='__main__':main()
