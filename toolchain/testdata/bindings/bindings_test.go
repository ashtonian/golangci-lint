package consumer

import "testing"

type sample struct {
	value [2]int
}

func (s *sample) first() *int { return &s.value[0] }

func TestIndependentBindings(t *testing.T) {
	values := map[int]sample{1: {value: [2]int{11, 12}}, 2: {value: [2]int{21, 22}}}
	var first, second *sample
	var field, element, receiver *int
	var view []int
	var read func() int
	if v, ok := values[1]; ok {
		first = &v
		view = v.value[:]
	}
	if v, ok := values[2]; ok {
		second = &v
	}
	if v, ok := values[1]; ok {
		field = &v.value[0]
	}
	if v, ok := values[2]; ok {
		element = &v.value[1]
	}
	if v, ok := values[1]; ok {
		receiver = v.first()
	}
	if v, ok := values[2]; ok {
		read = func() int { return v.value[0] }
	}

	first.value[0] = 33
	if first == second || view[0] != 33 || second.value[0] != 21 ||
		*field != 11 || *element != 22 || *receiver != 11 || read() != 21 {
		t.Fatalf("unexpected values after write: first %v, second %v, slice %v, field %d, element %d, receiver %d, closure %d", first, second, view, *field, *element, *receiver, read())
	}
}
