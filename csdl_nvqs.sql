-- CSDL Lý lịch nghĩa vụ quân sự (SQLite 3). Ngày ghi dạng YYYY-MM-DD.
PRAGMA foreign_keys = ON;

CREATE TABLE cong_dan (                          -- Mục I
  id                  INTEGER PRIMARY KEY,
  so_cccd             TEXT UNIQUE,               -- TEXT để giữ số 0 đầu
  ho_ten              TEXT NOT NULL,             -- tên thường dùng
  ho_ten_khai_sinh    TEXT,
  ngay_sinh           TEXT NOT NULL CHECK (ngay_sinh IS date(ngay_sinh)),
  gioi_tinh           TEXT CHECK (gioi_tinh IN ('Nam','Nữ')),
  noi_dk_khai_sinh    TEXT,
  que_quan            TEXT,
  dan_toc             TEXT,
  ton_giao            TEXT,
  quoc_tich           TEXT DEFAULT 'Việt Nam',
  noi_thuong_tru      TEXT,                      -- của gia đình
  noi_o_hien_tai      TEXT,
  thanh_phan_gia_dinh TEXT,
  thanh_phan_ban_than TEXT,
  trinh_do_van_hoa    TEXT,
  nam_tot_nghiep      INTEGER,
  nganh_nghe_dao_tao  TEXT,
  trinh_do_ngoai_ngu  TEXT,
  ngay_vao_dang       TEXT,
  ngay_chinh_thuc     TEXT,
  ngay_vao_doan       TEXT,
  khen_thuong         TEXT,
  ky_luat             TEXT,
  nghe_nghiep         TEXT,
  ngach_luong         TEXT,
  bac_luong           TEXT,
  noi_lam_viec        TEXT,
  so_con              INTEGER CHECK (so_con >= 0),
  so_con_cua_cha_me   INTEGER,
  so_trai             INTEGER,
  so_gai              INTEGER,
  con_thu             INTEGER
);

CREATE TABLE than_nhan (                         -- Cha, mẹ, vợ/chồng và mục II
  id           INTEGER PRIMARY KEY,
  cong_dan_id  INTEGER NOT NULL REFERENCES cong_dan(id) ON DELETE CASCADE,
  quan_he      TEXT NOT NULL,                    -- Cha, Mẹ, Vợ, Chồng, Anh, Chị, Em, Con...
  ben          TEXT NOT NULL DEFAULT 'Bản thân' CHECK (ben IN ('Bản thân','Vợ/Chồng')),
  ho_ten       TEXT NOT NULL,
  nam_sinh     INTEGER,
  con_song     INTEGER CHECK (con_song IN (0,1)),
  nghe_nghiep  TEXT,
  tinh_hinh_kinh_te_chinh_tri TEXT
);

CREATE TABLE qua_trinh (                         -- Mục III
  id           INTEGER PRIMARY KEY,
  cong_dan_id  INTEGER NOT NULL REFERENCES cong_dan(id) ON DELETE CASCADE,
  tu_thang     TEXT,                             -- YYYY-MM
  den_thang    TEXT,
  noi          TEXT,
  noi_dung     TEXT NOT NULL,
  ket_qua      TEXT
);

CREATE TABLE ho_so (                             -- mỗi công dân, mỗi năm tuyển quân
  id           INTEGER PRIMARY KEY,
  cong_dan_id  INTEGER NOT NULL REFERENCES cong_dan(id) ON DELETE CASCADE,
  nam_tuyen    INTEGER NOT NULL,
  ngay_lap     TEXT,
  trang_thai   TEXT NOT NULL DEFAULT 'Đang lập',
  UNIQUE (cong_dan_id, nam_tuyen)
);

CREATE TABLE y_kien (                            -- Mục IV, V, VI
  id           INTEGER PRIMARY KEY,
  ho_so_id     INTEGER NOT NULL REFERENCES ho_so(id) ON DELETE CASCADE,
  cap          TEXT NOT NULL,                    -- cơ quan nhận xét/kết luận
  noi_dung     TEXT,
  ngay_ky      TEXT,
  nguoi_ky     TEXT,
  chuc_vu      TEXT
);

CREATE INDEX idx_than_nhan ON than_nhan(cong_dan_id);
CREATE INDEX idx_qua_trinh ON qua_trinh(cong_dan_id);
CREATE INDEX idx_y_kien    ON y_kien(ho_so_id);

CREATE VIEW v_danh_sach AS
SELECT h.nam_tuyen, c.ho_ten, c.ngay_sinh, c.so_cccd,
       c.noi_thuong_tru, c.trinh_do_van_hoa, h.trang_thai
FROM ho_so h JOIN cong_dan c ON c.id = h.cong_dan_id;
