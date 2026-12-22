// Quản lý lý lịch NVQS (Go + SQLite)
package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	_ "embed"
	"encoding/base64"
	"encoding/csv"
	"encoding/hex"
	"fmt"
	h "html"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

//go:embed csdl_nvqs.sql
var schema string

const labelText = "so_cccd:Số CCCD|ho_ten:Họ tên|ho_ten_khai_sinh:Họ tên khai sinh|ngay_sinh:Ngày sinh|gioi_tinh:Giới tính|noi_dk_khai_sinh:Nơi ĐK khai sinh|que_quan:Quê quán|dan_toc:Dân tộc|ton_giao:Tôn giáo|quoc_tich:Quốc tịch|noi_thuong_tru:Nơi thường trú|noi_o_hien_tai:Nơi ở hiện tại|thanh_phan_gia_dinh:Thành phần gia đình|thanh_phan_ban_than:Thành phần bản thân|trinh_do_van_hoa:Trình độ văn hóa|nam_tot_nghiep:Năm tốt nghiệp|nganh_nghe_dao_tao:Ngành nghề đào tạo|trinh_do_ngoai_ngu:Ngoại ngữ|ngay_vao_dang:Ngày vào Đảng|ngay_chinh_thuc:Ngày chính thức|ngay_vao_doan:Ngày vào Đoàn|khen_thuong:Khen thưởng|ky_luat:Kỷ luật|nghe_nghiep:Nghề nghiệp|ngach_luong:Ngạch lương|bac_luong:Bậc lương|noi_lam_viec:Nơi làm việc, học tập|so_con:Số con|so_con_cua_cha_me:Số con của cha mẹ|so_trai:Số con trai|so_gai:Số con gái|con_thu:Là con thứ|quan_he:Quan hệ|ben:Gia đình bên|nam_sinh:Năm sinh|con_song:Sống/chết|tinh_hinh_kinh_te_chinh_tri:Tình hình kinh tế, chính trị|tu_thang:Từ tháng|den_thang:Đến tháng|noi:Nơi|noi_dung:Nội dung|ket_qua:Kết quả|nam_tuyen:Năm tuyển|ngay_lap:Ngày lập|trang_thai:Trạng thái|cap:Cơ quan|ngay_ky:Ngày ký|nguoi_ky:Người ký|chuc_vu:Chức vụ"

var (
	db     *sql.DB
	mu     sync.Mutex
	sess   = map[string]*S{}
	fails  = map[string]*F{}
	labels = map[string]string{}
	tables = map[string]string{"cong_dan": "Công dân", "than_nhan": "Thân nhân", "qua_trinh": "Quá trình", "ho_so": "Hồ sơ tuyển quân", "y_kien": "Ý kiến, kết luận"}
	parent = map[string]string{"than_nhan": "cong_dan_id", "qua_trinh": "cong_dan_id", "ho_so": "cong_dan_id", "y_kien": "ho_so_id"}
	roles  = map[string]string{"admin": "Quản trị", "nhap": "Nhập liệu", "xem": "Chỉ xem"}
)

type S struct {
	ten, mk, csrf, quyen string
	t                    time.Time
}
type F struct {
	n     int
	until time.Time
}
type row = map[string]string

func random(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		log.Fatal(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// PBKDF2-HMAC-SHA256, 1 khối, 200000 vòng
func hashpw(pw, salt string) string {
	m := hmac.New(sha256.New, []byte(pw))
	m.Write(append([]byte(salt), 0, 0, 0, 1))
	u := m.Sum(nil)
	out := append([]byte{}, u...)
	for i := 1; i < 200000; i++ {
		m.Reset()
		m.Write(u)
		u = m.Sum(u[:0])
		for j := range out {
			out[j] ^= u[j]
		}
	}
	return salt + "$" + hex.EncodeToString(out)
}

type querier interface {
	Query(string, ...any) (*sql.Rows, error)
}

// query trả về các dòng dạng chuỗi (NULL thành rỗng)
func query(q querier, s string, args ...any) (out []row) {
	rs, err := q.Query(s, args...)
	if err != nil {
		panic(err)
	}
	defer rs.Close()
	cols, _ := rs.Columns()
	for rs.Next() {
		v := make([]sql.NullString, len(cols))
		p := make([]any, len(cols))
		for i := range v {
			p[i] = &v[i]
		}
		if err := rs.Scan(p...); err != nil {
			panic(err)
		}
		r := row{}
		for i, c := range cols {
			r[c] = v[i].String
		}
		out = append(out, r)
	}
	if err := rs.Err(); err != nil {
		panic(err)
	}
	return
}

func cols(t string) (names []string, def row) {
	def = row{}
	for _, r := range query(db, "PRAGMA table_info("+t+")") {
		if n := r["name"]; n != "id" && n != parent[t] {
			names = append(names, n)
			def[n] = strings.Trim(r["dflt_value"], "'")
		}
	}
	return
}

func stamp(r row) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprint(r)))) }

func show(n, v string) string {
	if n == "con_song" {
		v = map[string]string{"1": "Còn sống", "0": "Đã chết"}[v]
	}
	return h.EscapeString(v)
}

func input(label, attr string) string {
	return "<label>" + label + "<input " + attr + "></label>"
}

func field(n, v string) string {
	var ctl string
	opts := map[string][]string{"gioi_tinh": {"", "Nam", "Nữ"}, "ben": {"Bản thân", "Vợ/Chồng"}, "con_song": {"", "1", "0"}}[n]
	switch {
	case opts != nil:
		ctl = `<select name="` + n + `">`
		for _, o := range opts {
			sel := ""
			if o == v {
				sel = " selected"
			}
			ctl += `<option value="` + o + `"` + sel + ">" + show(n, o) + "</option>"
		}
		ctl += "</select>"
	case n == "noi_dung" || n == "tinh_hinh_kinh_te_chinh_tri":
		ctl = `<textarea name="` + n + `" rows="5">` + h.EscapeString(v) + "</textarea>"
	default:
		kind := "text"
		if strings.HasPrefix(n, "ngay_") {
			kind = "date"
		} else if strings.HasSuffix(n, "_thang") {
			kind = "month"
		}
		ctl = `<input type="` + kind + `" name="` + n + `" value="` + h.EscapeString(v) + `">`
	}
	return "<label>" + labels[n] + ctl + "</label>"
}

func tok(u *S) string { return `<input type="hidden" name="csrf" value="` + u.csrf + `">` }

func page(w http.ResponseWriter, u *S, code int, title, body string) {
	nav := ""
	if u != nil {
		nav = `<a href="/">Danh sách</a>`
		if u.quyen == "admin" {
			nav += `<a href="/users">Người dùng</a>`
		}
		nav += `<a href="/pw">Đổi mật khẩu</a><form method="post" action="/logout">` + tok(u) + "<button>Thoát (" + h.EscapeString(u.ten) + ")</button></form>"
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	fmt.Fprintf(w, `<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>%s</title>
<style>body{font:15px Arial;max-width:1000px;margin:auto;padding:12px}nav{display:flex;gap:16px;align-items:center}table{width:100%%;border-collapse:collapse}td,th{border:1px solid #999;padding:5px;text-align:left}label{display:block;margin:8px 0}label input,label select,textarea{display:block;width:100%%;padding:6px;box-sizing:border-box}form{margin:0}</style>
<nav>%s</nav><h2>%s</h2>%s`, title, nav, title, body)
}

func auth(r *http.Request) *S {
	c, err := r.Cookie("sid")
	if err != nil {
		return nil
	}
	mu.Lock()
	defer mu.Unlock()
	s := sess[c.Value]
	if s == nil || time.Since(s.t) > time.Hour {
		return nil
	}
	x := query(db, "SELECT * FROM nguoi_dung WHERE ten=?", s.ten)
	if len(x) == 0 || x[0]["mk"] != s.mk {
		return nil
	}
	s.t = time.Now()
	cp := *s
	cp.quyen = x[0]["quyen"]
	return &cp
}

// nút Xóa (chỉ quản trị), có hỏi lại trước khi xóa
func delBtn(u *S, t string, r row, back string) string {
	if u.quyen != "admin" {
		return ""
	}
	f := `<form method="post" action="/del" style="display:inline" onsubmit="return confirm('Xóa bản ghi này và dữ liệu liên quan?')">` + tok(u)
	for _, kv := range [][2]string{{"_t", t}, {"_id", r["id"]}, {"_v", stamp(r)}, {"_back", back}} {
		f += `<input type="hidden" name="` + kv[0] + `" value="` + h.EscapeString(kv[1]) + `">`
	}
	return f + " <button>Xóa</button></form>"
}

func block(u *S, t, where, pid, back string) (string, []row) {
	rows := query(db, "SELECT * FROM "+t+" WHERE "+where+"=?", pid)
	names, _ := cols(t)
	o := "<h3>" + tables[t] + "</h3><table><tr>"
	for _, n := range names {
		o += "<th>" + labels[n]
	}
	o += "<th></tr>"
	for _, r := range rows {
		o += "<tr>"
		for _, n := range names {
			o += "<td>" + show(n, r[n])
		}
		o += "<td>"
		if u.quyen != "xem" {
			o += `<a href="/form?t=` + t + "&id=" + r["id"] + `">Sửa</a>` + delBtn(u, t, r, back)
		}
	}
	o += "</table>"
	if u.quyen != "xem" {
		o += `<a href="/form?t=` + t + "&p=" + pid + `">+ Thêm</a>`
	}
	return o, rows
}

func get(w http.ResponseWriter, r *http.Request, u *S) {
	q := r.URL.Query()
	edit := u.quyen != "xem"
	switch p := r.URL.Path; {
	case p == "/":
		s := "%" + q.Get("q") + "%"
		b := `<form><input name="q" value="` + h.EscapeString(q.Get("q")) + `" placeholder="Họ tên (đúng dấu) hoặc CCCD"><button>Tìm</button></form><p>`
		if edit {
			b += `<a href="/form?t=cong_dan">+ Thêm công dân</a> | `
		}
		b += `<a href="/csv">Xuất danh sách (Excel)</a></p><table><tr><th>Họ tên<th>Ngày sinh<th>CCCD<th>Thường trú<th>Thao tác</tr>`
		for _, x := range query(db, "SELECT * FROM cong_dan WHERE ho_ten LIKE ? OR IFNULL(so_cccd,'') LIKE ? ORDER BY id DESC LIMIT 200", s, s) {
			b += `<tr><td><a href="/view?id=` + x["id"] + `">` + h.EscapeString(x["ho_ten"]) + "</a><td>" + h.EscapeString(x["ngay_sinh"]) + "<td>" + h.EscapeString(x["so_cccd"]) + "<td>" + h.EscapeString(x["noi_thuong_tru"]) + "<td>"
			if edit {
				b += `<a href="/form?t=cong_dan&id=` + x["id"] + `">Sửa</a>` + delBtn(u, "cong_dan", x, "/")
			}
		}
		page(w, u, 200, "Danh sách công dân", b+"</table><p>Hiện tối đa 200 người mới nhất.</p>")
	case p == "/view":
		x := query(db, "SELECT * FROM cong_dan WHERE id=?", q.Get("id"))
		if len(x) == 0 {
			page(w, u, 404, "Không tìm thấy", "")
			return
		}
		c, id := x[0], x[0]["id"]
		b := ""
		if edit {
			b = `<a href="/form?t=cong_dan&id=` + id + `">Sửa sơ yếu lý lịch</a>` + delBtn(u, "cong_dan", c, "/")
		}
		b += "<table>"
		names, _ := cols("cong_dan")
		for _, n := range names {
			b += "<tr><th>" + labels[n] + "<td>" + h.EscapeString(c[n])
		}
		b += "</table>"
		for _, t := range []string{"than_nhan", "qua_trinh"} {
			o, _ := block(u, t, "cong_dan_id", id, "/view?id="+id)
			b += o
		}
		o, hs := block(u, "ho_so", "cong_dan_id", id, "/view?id="+id)
		b += o
		for _, x := range hs {
			o, _ := block(u, "y_kien", "ho_so_id", x["id"], "/view?id="+id)
			b += "<h4>Năm " + h.EscapeString(x["nam_tuyen"]) + "</h4>" + o
		}
		page(w, u, 200, h.EscapeString(c["ho_ten"]), b)
	case p == "/form" && edit && tables[q.Get("t")] != "":
		t, id := q.Get("t"), q.Get("id")
		names, v := cols(t)
		ver := ""
		if id != "" {
			x := query(db, "SELECT * FROM "+t+" WHERE id=?", id)
			if len(x) == 0 {
				page(w, u, 404, "Không tìm thấy", "")
				return
			}
			v, ver = x[0], stamp(x[0])
		}
		hid := tok(u)
		for _, kv := range [][2]string{{"_t", t}, {"_id", id}, {"_p", q.Get("p")}, {"_v", ver}} {
			hid += `<input type="hidden" name="` + kv[0] + `" value="` + h.EscapeString(kv[1]) + `">`
		}
		b := `<form method="post" action="/save">` + hid
		for _, n := range names {
			b += field(n, v[n])
		}
		b += "<button>Lưu</button></form>"
		if id != "" && u.quyen == "admin" {
			b += `<hr><form method="post" action="/del">` + hid + `<label><input type="checkbox" required> Xác nhận xóa (gồm cả dữ liệu con)</label><button>Xóa</button></form>`
		}
		page(w, u, 200, tables[t], b)
	case p == "/csv":
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", "attachment; filename=danh_sach.csv")
		w.Write([]byte("\ufeff"))
		c := csv.NewWriter(w)
		keys := []string{"nam_tuyen", "ho_ten", "ngay_sinh", "so_cccd", "noi_thuong_tru", "trinh_do_van_hoa", "trang_thai"}
		c.Write([]string{"Năm tuyển", "Họ tên", "Ngày sinh", "CCCD", "Thường trú", "Trình độ", "Trạng thái"})
		for _, x := range query(db, "SELECT * FROM v_danh_sach ORDER BY nam_tuyen, ho_ten") {
			var out []string
			for _, k := range keys {
				v := x[k]
				if v != "" && strings.ContainsRune("=+-@", rune(v[0])) {
					v = "'" + v
				} else if k == "so_cccd" && v != "" && strings.Trim(v, "0123456789") == "" {
					v = `="` + v + `"`
				}
				out = append(out, v)
			}
			c.Write(out)
		}
		c.Flush()
	case p == "/users" && u.quyen == "admin":
		b := "<table><tr><th>Tên<th>Quyền</tr>"
		for _, x := range query(db, "SELECT * FROM nguoi_dung") {
			b += "<tr><td>" + h.EscapeString(x["ten"]) + "<td>" + roles[x["quyen"]]
		}
		b += `</table><h3>Thêm, sửa hoặc đặt lại mật khẩu</h3><form method="post" action="/users">` + tok(u) + input("Tên", `name="ten" required`) + input("Mật khẩu (từ 8 ký tự)", `type="password" name="mk" minlength="8" required`) + `<label>Quyền<select name="quyen"><option value="xem">Chỉ xem</option><option value="nhap">Nhập liệu</option><option value="admin">Quản trị</option></select></label><button>Lưu</button></form>`
		page(w, u, 200, "Người dùng", b)
	case p == "/pw":
		page(w, u, 200, "Đổi mật khẩu", `<form method="post" action="/pw">`+tok(u)+input("Mật khẩu mới (từ 8 ký tự)", `type="password" name="mk" minlength="8" required`)+"<button>Đổi</button></form>")
	default:
		page(w, u, 404, "Không có trang hoặc không đủ quyền", "")
	}
}

func login(w http.ResponseWriter, r *http.Request, msg string) {
	page(w, nil, 200, "Đăng nhập", "<p>"+msg+`</p><form method="post" action="/login">`+input("Tên", `name="ten"`)+input("Mật khẩu", `type="password" name="mk"`)+"<button>Đăng nhập</button></form>")
}

func doLogin(w http.ResponseWriter, r *http.Request) {
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	mu.Lock()
	defer mu.Unlock()
	f := fails[ip]
	if f == nil {
		f = &F{}
		fails[ip] = f
	}
	if time.Now().Before(f.until) {
		login(w, r, "Sai nhiều lần, chờ 1 phút.")
		return
	}
	x := query(db, "SELECT * FROM nguoi_dung WHERE ten=?", r.PostFormValue("ten"))
	if len(x) > 0 {
		salt, _, _ := strings.Cut(x[0]["mk"], "$")
		if subtle.ConstantTimeCompare([]byte(hashpw(r.PostFormValue("mk"), salt)), []byte(x[0]["mk"])) == 1 {
			sid := random(32)
			sess[sid] = &S{ten: x[0]["ten"], mk: x[0]["mk"], csrf: random(16), t: time.Now()}
			delete(fails, ip)
			http.SetCookie(w, &http.Cookie{Name: "sid", Value: sid, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
			http.Redirect(w, r, "/", 303)
			return
		}
	}
	if f.n++; f.n%5 == 0 {
		f.until = time.Now().Add(time.Minute)
	}
	login(w, r, "Sai tên hoặc mật khẩu.")
}

func post(w http.ResponseWriter, r *http.Request, u *S) {
	f := func(k string) string { return strings.TrimSpace(r.PostFormValue(k)) }
	back := func() { http.Redirect(w, r, "/", 303) }
	exec := func(s string, a ...any) {
		if _, err := db.Exec(s, a...); err != nil {
			panic(err)
		}
	}
	p := r.URL.Path
	switch {
	case u == nil || f("csrf") != u.csrf:
		back()
	case p == "/logout":
		c, _ := r.Cookie("sid")
		mu.Lock()
		delete(sess, c.Value)
		mu.Unlock()
		back()
	case p == "/pw" && len(f("mk")) >= 8:
		exec("UPDATE nguoi_dung SET mk=? WHERE ten=?", hashpw(f("mk"), random(16)), u.ten)
		back()
	case p == "/users" && u.quyen == "admin" && f("ten") != "" && len(f("mk")) >= 8 && roles[f("quyen")] != "":
		if f("ten") == u.ten {
			page(w, u, 400, "Không tự sửa quyền của mình", `<a href="/pw">Đổi mật khẩu tại đây</a>`)
			return
		}
		exec("INSERT OR REPLACE INTO nguoi_dung VALUES(?,?,?)", f("ten"), hashpw(f("mk"), random(16)), f("quyen"))
		http.Redirect(w, r, "/users", 303)
	default:
		save(w, r, u, f)
	}
}

func save(w http.ResponseWriter, r *http.Request, u *S, f func(string) string) {
	t, id, p := f("_t"), f("_id"), r.URL.Path
	if tables[t] == "" || u.quyen == "xem" || (p != "/save" && p != "/del") || (p == "/del" && u.quyen != "admin") {
		page(w, u, 403, "Không đủ quyền", "")
		return
	}
	names, _ := cols(t)
	tx, err := db.Begin()
	if err != nil {
		panic(err)
	}
	defer tx.Rollback()
	if id != "" {
		old := query(tx, "SELECT * FROM "+t+" WHERE id=?", id)
		if len(old) == 0 || stamp(old[0]) != f("_v") {
			page(w, u, 409, "Chưa lưu", "Người khác vừa sửa hoặc xóa bản ghi này. Bấm Quay lại, chép phần đã nhập rồi mở lại trang.")
			return
		}
	}
	var vals []any
	for _, n := range names {
		if v := f(n); v != "" {
			vals = append(vals, v)
		} else {
			vals = append(vals, nil)
		}
	}
	switch {
	case p == "/del":
		_, err = tx.Exec("DELETE FROM "+t+" WHERE id=?", id)
	case id != "":
		_, err = tx.Exec("UPDATE "+t+" SET "+strings.Join(names, "=?,")+"=? WHERE id=?", append(vals, id)...)
	default:
		if parent[t] != "" {
			names, vals = append(names, parent[t]), append(vals, f("_p"))
		}
		_, err = tx.Exec("INSERT INTO "+t+"("+strings.Join(names, ",")+") VALUES("+strings.Repeat("?,", len(names)-1)+"?)", vals...)
	}
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		page(w, u, 400, "Chưa lưu", "Dữ liệu thiếu hoặc trùng (Họ tên, Ngày sinh, CCCD, ô bắt buộc). Chi tiết: "+h.EscapeString(err.Error()))
	} else if back := f("_back"); p == "/del" && strings.HasPrefix(back, "/view?id=") {
		http.Redirect(w, r, back, 303)
	} else if t == "cong_dan" {
		http.Redirect(w, r, "/", 303)
	} else {
		page(w, u, 200, "Đã xong", `<a href="javascript:history.go(-2)">Quay lại hồ sơ</a> (nhấn F5 để cập nhật)`)
	}
}

func initDB(dir string) {
	path := filepath.Join(dir, "nvqs.db")
	_, statErr := os.Stat(path)
	var err error
	db, err = sql.Open("sqlite3", "file:"+filepath.ToSlash(path)+"?_foreign_keys=1&_busy_timeout=15000&_journal_mode=WAL&_txlock=immediate")
	if err != nil {
		log.Fatal(err)
	}
	must := func(s string, a ...any) {
		if _, err := db.Exec(s, a...); err != nil {
			log.Fatal(err)
		}
	}
	if os.IsNotExist(statErr) {
		must(schema)
	}
	must("CREATE TABLE IF NOT EXISTS nguoi_dung(ten TEXT PRIMARY KEY, mk TEXT NOT NULL, quyen TEXT NOT NULL)")
	if len(query(db, "SELECT 1 FROM nguoi_dung")) == 0 {
		pw := "admin"
		must("INSERT INTO nguoi_dung VALUES('admin',?,'admin')", hashpw(pw, random(16)))
		fmt.Printf("*** Tài khoản đầu tiên: admin / %s  (ghi lại, rồi đổi mật khẩu) ***\n", pw)
	}
	bk := filepath.Join(dir, "backup")
	os.MkdirAll(bk, 0700)
	tmp := filepath.Join(bk, "tmp.db")
	os.Remove(tmp)
	must("VACUUM INTO ?", tmp)
	if err := os.Rename(tmp, filepath.Join(bk, "nvqs_"+time.Now().Format("2006-01-02")+".db")); err != nil {
		log.Println("Sao lưu lỗi:", err)
	}
}

func main() {
	for _, x := range strings.Split(labelText, "|") {
		k, v, _ := strings.Cut(x, ":")
		labels[k] = v
	}
	exe, err := os.Executable()
	if err != nil {
		log.Fatal(err)
	}
	initDB(filepath.Dir(exe))
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 200000)
		u := auth(r)
		switch {
		case r.Method == "POST" && r.URL.Path == "/login":
			doLogin(w, r)
		case r.Method == "POST":
			post(w, r, u)
		case u == nil:
			login(w, r, "")
		default:
			get(w, r, u)
		}
	})
	fmt.Println("Máy này: http://localhost:8000")
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && n.IP.IsPrivate() {
			fmt.Printf("Máy khác trong LAN: http://%s:8000\n", n.IP)
		}
	}
	log.Fatal(http.ListenAndServe(":8000", nil))
}
