package main

// telnetStockRoute 表示 Telnet 连接已确认“原厂固件”后，一键刷入按钮应走的流程。
type telnetStockRoute int

const (
	telnetStockRouteNormal telnetStockRoute = iota
	telnetStockRouteNeedManualBoard
	telnetStockRouteStockFlash
)

// resolveTelnetStockRoute 在 Telnet 已确认原厂固件时强制要求手动选择机型；
// 只有手动选择了具体机型，才允许转入“原厂固件刷 U-Boot”流程。
func resolveTelnetStockRoute(isTelnetStock bool, manualBoardIdx int) telnetStockRoute {
	if !isTelnetStock {
		return telnetStockRouteNormal
	}
	if manualBoardIdx <= 0 {
		return telnetStockRouteNeedManualBoard
	}
	return telnetStockRouteStockFlash
}
