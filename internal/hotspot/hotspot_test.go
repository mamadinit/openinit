package hotspot

import "testing"

func TestValidate(t *testing.T) {
	for _, c := range []struct {
		o  Options
		ok bool
	}{{Options{"خانه", "12345678", ""}, true}, {Options{"", "12345678", ""}, false}, {Options{"a", "1234567", ""}, false},
		{Options{"a", "رمزفارسی", ""}, false}} {
		if (Validate(c.o) == nil) != c.ok {
			t.Errorf("%+v", c.o)
		}
	}
}
