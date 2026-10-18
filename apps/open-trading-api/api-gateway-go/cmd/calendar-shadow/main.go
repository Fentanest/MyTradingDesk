// calendar-shadow: CALIMP-P1 외부 달력 그림자 비교 CLI(읽기 전용).
// 운영 달력(-data-root/shared/wts-calendar.json)은 읽기만 하고, -fetch 면 공개 주소에서
// -import-dir 로 받은 뒤 비교 보고를 -out 에 쓴다. 이미지에는 포함되지 않는 호스트 도구다.
package main

import (
	"flag"
	"log"
	"time"

	"github.com/koreainvestment/open-trading-api/api-gateway-go/handlers"
)

func main() {
	dataRoot := flag.String("data-root", "", "운영 데이터 루트(읽기 전용)")
	importDir := flag.String("import-dir", "", "외부 달력 그림자 묶음 폴더(필수, 운영 데이터 폴더 밖)")
	out := flag.String("out", "", "보고 출력 폴더")
	fetch := flag.Bool("fetch", false, "비교 전에 공개 주소에서 -import-dir 로 받기")
	flag.Parse()
	if *dataRoot == "" || *importDir == "" || *out == "" {
		log.Fatal("-data-root·-import-dir·-out 은 필수")
	}
	if err := handlers.MarketCalendarShadow(*dataRoot, *importDir, *out, *fetch, time.Now()); err != nil {
		log.Fatal(err)
	}
}
