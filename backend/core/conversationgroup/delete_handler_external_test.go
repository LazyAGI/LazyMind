package conversationgroup_test

import (
	"lazymind/core/chat"
	"lazymind/core/conversationgroup"
)

func init() {
	conversationgroup.DeleteGroupForTest = chat.DeleteConversationGroup
}
