package metrics

import "time"

// tier は 1 つの刻みの履歴。Step ごとに 1 点、Keep の長さだけ持つ。
type tier struct {
	Step time.Duration
	Keep time.Duration
}

// tiers は履歴の刻み。10 秒ごとに読んだ値を、1 分と 10 分の平均にもまとめる。
// 1 時間までは 10 秒刻み、24 時間までは 1 分刻み、7 日までは 10 分刻みで見られる。
var tiers = []tier{
	{Step: 10 * time.Second, Keep: time.Hour},
	{Step: time.Minute, Keep: 24 * time.Hour},
	{Step: 10 * time.Minute, Keep: 7 * 24 * time.Hour},
}

// Retention は履歴を残す長さ (いちばん粗い刻みの Keep)。
var Retention = tiers[len(tiers)-1].Keep

// point は履歴の 1 点。T は Unix 時刻 (秒)。まとめた点では、その刻みの始まりの時刻。
type point interface {
	HostPoint | NodePoint
}

// series は 1 つの対象 (ホスト、ノード) の履歴。Tiers[i] が tiers[i] の点で、古い順に並ぶ。
// Acc[i] は tiers[i] (i >= 1) のまだ閉じていない刻みに入る生の点 (平均して Tiers[i] に足す)。
// ファイルに書き出すので、フィールドはすべて公開する。
type series[P point] struct {
	Tiers [][]P `json:"tiers"`
	Acc   [][]P `json:"acc"`
}

func newSeries[P point]() *series[P] {
	return &series[P]{Tiers: make([][]P, len(tiers)), Acc: make([][]P, len(tiers))}
}

// fix は読み込んだ履歴の刻みの数を今の tiers に合わせる。
func (s *series[P]) fix() {
	for len(s.Tiers) < len(tiers) {
		s.Tiers = append(s.Tiers, nil)
	}
	for len(s.Acc) < len(tiers) {
		s.Acc = append(s.Acc, nil)
	}
	s.Tiers, s.Acc = s.Tiers[:len(tiers)], s.Acc[:len(tiers)]
}

func timeOf[P point](p P) int64 {
	switch v := any(p).(type) {
	case HostPoint:
		return v.T
	case NodePoint:
		return v.T
	}
	return 0
}

// mean は点の平均を、時刻 t の点として返す。
func mean[P point](ps []P, t int64) P {
	var out P
	n := float64(len(ps))
	avg := func(sum float64) float64 { return round(sum/n, 3) }
	switch o := any(&out).(type) {
	case *HostPoint:
		for _, p := range ps {
			h := any(p).(HostPoint)
			o.CPU += h.CPU
			o.Mem += h.Mem
			o.Swap += h.Swap
			o.PSICPU += h.PSICPU
			o.PSIMem += h.PSIMem
			o.PSIMemFull += h.PSIMemFull
		}
		o.CPU, o.Mem, o.Swap = avg(o.CPU), avg(o.Mem), avg(o.Swap)
		o.PSICPU, o.PSIMem, o.PSIMemFull = avg(o.PSICPU), avg(o.PSIMem), avg(o.PSIMemFull)
		o.T = t
	case *NodePoint:
		for _, p := range ps {
			v := any(p).(NodePoint)
			o.CPU += v.CPU
			o.Mem += v.Mem
		}
		o.CPU, o.Mem = avg(o.CPU), avg(o.Mem)
		o.T = t
	}
	return out
}

func bucketOf(t int64, step time.Duration) int64 {
	s := int64(step / time.Second)
	return t - ((t%s)+s)%s
}

// add は生の点 (10 秒ごとに読んだ値) を足す。古くなった点は消す。
func (s *series[P]) add(p P) {
	t := timeOf(p)
	s.Tiers[0] = append(s.Tiers[0], p)
	for i := 1; i < len(tiers); i++ {
		b := bucketOf(t, tiers[i].Step)
		if acc := s.Acc[i]; len(acc) > 0 && bucketOf(timeOf(acc[0]), tiers[i].Step) != b {
			s.Tiers[i] = append(s.Tiers[i], mean(acc, bucketOf(timeOf(acc[0]), tiers[i].Step)))
			s.Acc[i] = acc[:0:0]
		}
		s.Acc[i] = append(s.Acc[i], p)
	}
	s.prune(t)
}

// prune は now より Keep 以上古い点を消す。
func (s *series[P]) prune(now int64) {
	for i, tr := range tiers {
		cut := now - int64(tr.Keep/time.Second)
		ps := s.Tiers[i]
		k := 0
		for k < len(ps) && timeOf(ps[k]) < cut {
			k++
		}
		if k > 0 {
			s.Tiers[i] = append(ps[:0:0], ps[k:]...)
		}
		if acc := s.Acc[i]; len(acc) > 0 && timeOf(acc[len(acc)-1]) < cut {
			s.Acc[i] = nil
		}
	}
}

// last は最後に足した点。無ければ false。
func (s *series[P]) last() (P, bool) {
	var zero P
	if ps := s.Tiers[0]; len(ps) > 0 {
		return ps[len(ps)-1], true
	}
	return zero, false
}

// newest は持っている点のうちいちばん新しい時刻 (無ければ 0)。
func (s *series[P]) newest() int64 {
	var t int64
	for i := range tiers {
		if ps := s.Tiers[i]; len(ps) > 0 && timeOf(ps[len(ps)-1]) > t {
			t = timeOf(ps[len(ps)-1])
		}
		if acc := s.Acc[i]; len(acc) > 0 && timeOf(acc[len(acc)-1]) > t {
			t = timeOf(acc[len(acc)-1])
		}
	}
	return t
}

// window は tiers[i] の点のうち since 以降のものを返す。まだ閉じていない刻みも、その時点の平均として最後に足す。
func (s *series[P]) window(i int, since int64) []P {
	out := []P{}
	for _, p := range s.Tiers[i] {
		if timeOf(p) >= since {
			out = append(out, p)
		}
	}
	if acc := s.Acc[i]; i > 0 && len(acc) > 0 {
		b := bucketOf(timeOf(acc[0]), tiers[i].Step)
		if b >= since {
			out = append(out, mean(acc, b))
		}
	}
	return out
}
