module github.com/fentanest/mytradingdesk/ls-coordinator

go 1.22.0

require github.com/fentanest/mytradingdesk/order-guard-go v0.0.0

require github.com/fentanest/mytradingdesk/pkg/svckit v0.0.0

replace github.com/fentanest/mytradingdesk/order-guard-go => ../order-guard-go

replace github.com/fentanest/mytradingdesk/pkg/svckit => ../pkg/svckit
