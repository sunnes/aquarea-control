package automation_test

import (
	"net/http"
	"strconv"
)

func httpPost(url string) (*http.Response, error) { return http.Post(url, "", nil) }
func jsonNum(v float64) string                    { return strconv.FormatFloat(v, 'f', -1, 64) }
