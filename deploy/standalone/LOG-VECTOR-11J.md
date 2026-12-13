# 11J · Bảo trì Vector và kiểm thử tải Local, Agent

## Khi nào cần đổi image?

Đổi rule, bộ lọc, đích hoặc định dạng dùng **Sync configuration** và chờ `Synced`. Vector vẫn chạy độc lập khi mất kết nối tới Portainer. Chỉ thay container trong cửa sổ bảo trì phiên bản. Tính năng dành cho quản trị viên toàn cục trên Docker Standalone Linux. Local đã chuyển từ trình ghi cũ, host đang chuyển đổi hoặc có yêu cầu dừng chưa hoàn tất không đủ điều kiện.

Portainer cố định digest của hai bản Alpine trong [mã collector](../../api/http/handler/stacks/log_collector.go). Bản mặc định là 0.63.0. Chỉ dùng 0.62.0 để quay lui có kiểm soát. Hãy xác nhận kiến trúc và khả năng tải cả hai image trên host đích. API chỉ nhận hành động `upgrade` hoặc `downgrade` kèm environment, Docker host ID và ID container hiện hành.

## Quy trình từng host

1. Chọn **Log mappings → Collectors** và đúng environment. Ghi lại ID, phiên bản, volume, rule đang chạy và chính sách worker. Dừng phát dữ liệu ở ứng dụng. Chờ **View delivery and retention** báo các hàng đợi trống. Đối chiếu ID cuối tại từng đích. Nếu thiếu dữ liệu hoặc không kiểm tra được, hoãn bảo trì. Portainer không tự xác nhận đích đã ghi đủ.
2. Dừng từng rule khi collector còn chạy. Đồng bộ, chờ `Synced`, cùng revision yêu cầu và áp dụng, không còn reader hoặc route. Chọn **Stop Vector** và chờ `Paused`. Log phát trong thời gian tạm dừng có thể mất.
3. Nếu dùng [Host worker](LOG-VECTOR-11H.md), dừng service gắn với **ID đầy đủ cũ**. Sao lưu DB và các volume nhất quán khi các tiến trình ghi đã ngừng. Giữ bản sao riêng của cấu hình worker và các tùy chọn systemd.

   ```bash
   systemctl disable --now "portainer-logstore@$old_id.service"
   install -m 0755 deploy/standalone/logstore/run.sh /usr/local/sbin/portainer-logstore
   ```

4. Chọn **Downgrade to 0.62.0** hoặc **Upgrade to 0.63.0**, xác nhận và làm mới trạng thái. Kiểm tra phiên bản, ID mới, volume cũ và `Paused`. Bản mới chỉ được đăng ký sau khi Vector xác nhận revision rỗng với SHA, phiên khởi động và ACK mới, rồi dừng lại. Container cũ được bỏ sau khi đăng ký thành công.
5. Với worker, lấy ID mới từ đúng Docker daemon. Đối chiếu với Portainer. Áp lại cấu hình systemd cho ID mới theo [11I](LOG-VECTOR-11I.md), giữ đúng quyền đã duyệt cho `-manage-retention` và `-apply-retention`. Không chạy lại `init` trên volume đã có dữ liệu.

   ```bash
   new_id=$(docker inspect --format '{{.Id}}' portainer-vector)
   systemctl daemon-reload
   systemctl enable --now "portainer-logstore@$new_id.service"
   ```

6. Chọn **Start Vector**. Chờ `Synced`, kiểm tra worker, quota và retention. Bật lại từng rule, chờ ACK rồi phát thử một ID thuộc bộ lọc và một ID ngoài bộ lọc. Đối chiếu file, object và truy vấn trước khi mở lại tải. Nếu cần quay lui, lặp lại quy trình với phiên bản còn lại. Khi đã đổi ID, worker phải được gắn lại kể cả khi quay lui.

**Nếu thao tác bị ngắt**, giữ nguyên các container và volume, khôi phục kết nối rồi chờ Portainer đối chiếu. Nhật ký trong DB giúp khôi phục tên cũ nếu chưa ghi nhận ID mới hoặc dọn container cũ sau khi đã ghi nhận. Khi tên, nhãn, image hoặc mount không đúng, Portainer dừng xử lý để quản trị viên kiểm tra. Nếu quay về ID cũ, bật lại worker theo ID đó. Không ép xóa bằng tên.

## Phân biệt đồng bộ và đọc log

`Synced` xác nhận Vector đã áp dụng đúng cấu hình. Khi Compose đang thay replica, màn hình stack có thể đã liệt kê container ở trạng thái `Created`. Chỉ container đang chạy và vượt qua kiểm tra nguồn mới được thêm vào cấu hình. Nếu một rule đang bật nhưng không có reader, **Collectors** hiển thị ID của rule để kiểm tra. Xem trạng thái Docker, quyền, các đích và rule ghi đè theo service. Khi replica đã chạy, chờ vòng đối chiếu tự động hoặc chọn **Sync configuration**. Kiểm tra số route và một ID mới tại đích trước khi xác nhận đã có dữ liệu.

**Khi còn sự kiện chờ**, giữ nguyên collector và các rule. Kiểm tra ô Buffered, số lần lỗi, trạng thái worker và dung lượng đĩa, làm mới mẫu rồi so sánh ID cuối cùng tại từng đích. Trong một lượt thử có S3 trả HTTP 503, Host còn 2 trong 20 sự kiện trong buffer sau 45 giây dù Loki đã nhận đủ. Chưa xác định được thời điểm giao hai sự kiện đó. Nếu số liệu không tiến triển, lưu lại revision, thời gian và các bộ đếm, hoãn bảo trì và kiểm tra từng đích. Không xóa volume hoặc đổi phiên bản để buộc xả hàng đợi.

## Dung lượng log nguồn

**View delivery and retention** hiển thị `max-size` nhỏ nhất có giá trị dương của driver Docker `json-file` trong nhóm replica đang được theo dõi cho từng rule. Giá trị dưới 1 MiB hiện cảnh báo. Đây là ngưỡng gợi ý. Khi không có số liệu, kiểm tra driver và tùy chọn từng container trên Docker host.

```bash
docker inspect --format '{{json .HostConfig.LogConfig}}' "$source_id"
```

Ước lượng theo tốc độ ghi cao điểm tính bằng byte/giây, khoảng gián đoạn cần chịu được và chi phí đóng gói JSON. Kiểm tra cả giới hạn đĩa và `max-file`. Thử lại với tải thực và đối chiếu ID từ nguồn. Xoay file dồn dập có thể làm luồng Docker thiếu hoặc lặp dòng ngay trước Vector. Tăng buffer tại đích hay retention Host không khôi phục các dòng này. Portainer không tự sửa cấu hình Docker. Thay đổi logging trong Compose thường cần tạo lại container.

## Chạy lại trong lab

Dùng daemon thử nghiệm riêng và chuẩn bị image như [hướng dẫn Local và Agent](LOG-AGENT.md). Chạy từ gốc repo. Bài hai daemon cần Docker lồng nhau có đặc quyền. Không dùng dữ liệu thật.

```bash
docker pull timberio/vector:0.62.0-alpine
docker pull timberio/vector:0.63.0-alpine
bash deploy/standalone/tests/vector_images.sh
TEST_VECTOR_IMAGES=1 bash deploy/standalone/tests/logstore_lifecycle.sh
python3 deploy/standalone/tests/vector_source_rotation.py
TEST_VECTOR_STORAGE=1 bash deploy/standalone/tests/vector_acceptance.sh
TEST_VECTOR_STORAGE=1 TEST_VECTOR_STRESS=1 VECTOR_OUTAGE_SECONDS=180 \
  bash deploy/standalone/tests/vector_acceptance.sh
```

- Bài image thử lần lượt Local và Agent. Bài worker riêng thay container giữ namespace, giữ cùng volume và xác minh quota, số ngày retention sau khi gắn lại.
- Bài nguồn so sánh ba cặp 400 dòng với file 10 KiB và 8 MiB. Bài tải thấp kiểm tra xoay file 10 KiB. Bài tải lớn dùng 8 MiB. Đặt `VECTOR_STRESS_LOG_SIZE=10k` để thử tái hiện lỗi mất log. Kết quả phụ thuộc tốc độ ghi và Docker host.
- Bài tải lớn cho phép mất kết nối 60–900 giây, mặc định 180. Có bốn đợt SQL thật trên PostgreSQL Local và log mô phỏng tại Agent. Đối chiếu từng ID và động từ, loại app B, kiểm tra PID, yêu cầu dừng chưa xác nhận, trạng thái hàng đợi, các đích, quyền tenant và sáu lần thay toàn bộ replica. Kiểm tra log từng replica sau khi đồng bộ. Không suy ra tính liên tục trong khoảng container bị thay.
- Trước khi mở rộng, cần thử trên máy vật lý tách biệt, S3 thật, cấu hình xoay file thực tế và thời gian gián đoạn theo yêu cầu vận hành. Dừng nếu thiếu hoặc trùng ID, ghi sai đích, sai quyền, không xác minh được revision hoặc không giữ được quota và retention. Xem [quy trình phát hành](RELEASE.md).
