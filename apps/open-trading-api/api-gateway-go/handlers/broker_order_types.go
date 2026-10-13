package handlers

type brokerOrderExecuteRequest struct {
	Resolution *OrderResolution
	StockCode  string
	StockName  string
	Action     string
	OrderType  string
	Intent     string
	Price      int
	Quantity   int
	// Venue는 국장 주문 거래소(KRX/NXT/SOR). 토스는 주문 단위 선택자가 없어 빈 값만 받는다.
	Venue string
	// B2 브로커 잔류 스톱: IsBrokerStop=true면 진입을 브로커 서버 스톱으로 발주.
	// StopPrice = 트리거가(KIS CNDT_PRIC / 키움 cond_uv). 기본값(false/0)이면 일반 주문.
	IsBrokerStop bool
	StopPrice    int
}

type brokerOrderCancelRequest struct {
	Resolution *OrderResolution
	OrderNo    string
	StockCode  string
	Qty        int
	Price      int
	IsModify   bool
}
