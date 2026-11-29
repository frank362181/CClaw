/**
* 协商、根据用户问题探测目录/NER、审批事件等的可观测性业务定义
**/

package observatory

import (
	"my.favorite/cclawservice/model/dataaccessor"
	pCommon "my.favorite/platformutility/common"
)

type onNegotiateEvent func(e NegotiationEvent)
type onProbeEvent func(e ProbeEvent)
type onDenyEvent func(e DenyEvent)
type onApproveEvent func(e ApprovalEvent)

// InteractiveObserver 交互界面可观测事件的结构对象
type InteractiveObserver struct {
	accessor dataaccessor.IObservabilityAccessor
	masker   *pCommon.Masker
}

func (i *InteractiveObserver) onNegotiate(e NegotiationEvent) {}

func (i *InteractiveObserver) onProbe(e ProbeEvent) {}

func (i *InteractiveObserver) onDeny(e DenyEvent) {}

func (i *InteractiveObserver) onApprove(e ApprovalEvent) {}
