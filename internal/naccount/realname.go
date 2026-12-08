package naccount

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// RealName 用户自己的实名信息
type RealName struct {
	Name string `json:"name"`
	ID   string `json:"id"`
}

// 身份证前 17 位的加权因子与模值（GB 11643-1999）
var idWeights = [17]int{7, 9, 10, 5, 8, 4, 2, 1, 6, 3, 7, 9, 10, 5, 8, 4, 2}
var idCheckCodes = [11]byte{'1', '0', 'X', '9', '8', '7', '6', '5', '4', '3', '2'}

// ValidateIDCard 校验 18 位身份证号（格式 + 校验位 + 出生日期）
func ValidateIDCard(id string) error {
	id = strings.TrimSpace(strings.ToUpper(id))
	if len(id) != 18 {
		return fmt.Errorf("身份证号应为 18 位，现在是 %d 位", len(id))
	}
	for i := 0; i < 17; i++ {
		if id[i] < '0' || id[i] > '9' {
			return fmt.Errorf("第 %d 位不是数字", i+1)
		}
	}
	last := id[17]
	if (last < '0' || last > '9') && last != 'X' {
		return fmt.Errorf("最后一位应为数字或 X")
	}

	// 出生日期
	birth := id[6:14]
	y, _ := strconv.Atoi(birth[0:4])
	m, _ := strconv.Atoi(birth[4:6])
	d, _ := strconv.Atoi(birth[6:8])
	if y < 1900 || y > time.Now().Year() {
		return fmt.Errorf("出生年份不合理：%d", y)
	}
	if m < 1 || m > 12 {
		return fmt.Errorf("出生月份不合理：%d", m)
	}
	t := time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.Local)
	if t.Day() != d || int(t.Month()) != m {
		return fmt.Errorf("出生日期不合理：%d-%d-%d", y, m, d)
	}

	// 校验位
	sum := 0
	for i := 0; i < 17; i++ {
		sum += int(id[i]-'0') * idWeights[i]
	}
	want := idCheckCodes[sum%11]
	if last != want {
		return fmt.Errorf("校验位不对（应为 %c）", want)
	}
	return nil
}

// MaskID 打码显示身份证号，只留前 3 位与后 4 位
func MaskID(id string) string {
	id = strings.TrimSpace(id)
	if len(id) < 8 {
		return "***"
	}
	return id[:3] + strings.Repeat("*", len(id)-7) + id[len(id)-4:]
}

// MaskName 打码显示姓名（只留姓氏）
func MaskName(name string) string {
	r := []rune(strings.TrimSpace(name))
	if len(r) == 0 {
		return "*"
	}
	return string(r[0]) + strings.Repeat("*", len(r)-1)
}
