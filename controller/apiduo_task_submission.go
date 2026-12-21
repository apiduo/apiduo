package controller

import (
	"context"
	"time"

	"github.com/gin-gonic/gin"
)

// taskPostAcceptTimeout bounds the persistence and settlement tail after an
// upstream task submission succeeded. The work exists upstream at this point,
// so the tail is detached from client cancellation (matching the Responses and
// image protocol bridges) and bounded so a stuck database cannot pin a handler.
const taskPostAcceptTimeout = 30 * time.Second

// detachTaskPersistenceContext swaps the gin request context for a non-cancellable
// bounded copy and returns a restore function for the caller's defer.
func detachTaskPersistenceContext(c *gin.Context) func() {
	previous := c.Request
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), taskPostAcceptTimeout)
	c.Request = c.Request.Clone(ctx)
	return func() {
		c.Request = previous
		cancel()
	}
}
