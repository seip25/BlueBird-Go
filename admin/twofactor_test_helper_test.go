package admin

import (
	"time"

	"github.com/seip25/bluebird-go/otp"
)

func testGenerateTOTP(secret string) string {
	code, _ := otp.Code(secret, time.Now())
	return code
}
