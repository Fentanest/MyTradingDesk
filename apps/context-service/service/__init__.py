"""Context aggregation service package.

BL-4 결론: provider/config 모듈보다 먼저 owner secret-file을 읽는다. 각 adapter에
loader를 분산하거나 늦은 app startup hook에서 읽는 안은 import-time 설정 고정과 누락
경로가 생겨 기각한다.
"""

from .secret_files import load_owner_secret_files

load_owner_secret_files()
