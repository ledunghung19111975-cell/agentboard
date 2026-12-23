package model

import (
	"fmt"
	"strconv"
	"strings"
)

func number(digits string) (int, bool) {
	if digits == "" || strings.Trim(digits, "0123456789") != "" {
		return 0, false
	}
	n, err := strconv.Atoi(digits)
	return n, err == nil
}

func canonical(id, prefix, label string) (string, error) {
	s := strings.ToUpper(strings.TrimSpace(id))
	if strings.HasPrefix(s, prefix) {
		s = strings.TrimPrefix(s[1:], "-")
	}
	n, ok := number(s)
	if !ok || n < 1 {
		return "", E(CodeInvalidField, "%s编号格式应为 %s-001，现为「%s」", label, prefix, id)
	}
	return fmt.Sprintf("%s-%03d", prefix, n), nil
}
func idNumber(id, prefix string) (int, bool) {
	s, ok := strings.CutPrefix(id, prefix+"-")
	if !ok {
		return 0, false
	}
	return number(s)
}
func validID(id, prefix string) bool {
	n, ok := idNumber(id, prefix)
	return ok && n > 0 && len(id) >= 5 && (len(id) == 5 || id[2] != '0')
}

func CanonicalID(id string) (string, error)     { return canonical(id, "T", "任务") }
func CanonicalMainID(id string) (string, error) { return canonical(id, "M", "主线") }
func IDNumber(id string) (int, bool)            { return idNumber(id, "T") }
func MainIDNumber(id string) (int, bool)        { return idNumber(id, "M") }
func ValidID(id string) bool                    { return validID(id, "T") }
func ValidMainID(id string) bool                { return validID(id, "M") }
