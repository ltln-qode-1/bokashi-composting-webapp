/** Copy for the admin retention and motivation cards on the overview. */
export const adminInsights = {
  retention: {
    title: "Giữ chân người dùng",
    sub: "Tỉ lệ người dùng mới trong kỳ quay lại sau ngày đầu tiên, chỉ tính những người đã đủ thời gian để đo.",
    empty: "Chưa có người dùng mới đủ lâu để đo tỉ lệ quay lại.",
    notMeasured: "Chưa đo được",
    items: [
      { key: "d1", label: "Ngày 1", hint: "Quay lại sau 1 ngày" },
      { key: "d7", label: "Ngày 7", hint: "Quay lại sau 7 ngày" },
      { key: "d30", label: "Ngày 30", hint: "Quay lại sau 30 ngày" },
    ] as const,
  },
  motivation: {
    title: "Động lực duy trì",
    sub: "Điểm danh, chuỗi ngày liên tiếp, huy hiệu và mức hoàn thành trong kỳ.",
    empty: "Chưa có lượt điểm danh hay hoàn thành nào trong khoảng này.",
    checkinUsers: "Người điểm danh",
    avgStreak: "Chuỗi trung bình",
    streakDays: (n: string) => `${n} ngày`,
    badgesEarned: "Huy hiệu đã nhận",
    funnelTitle: "Hoàn thành theo bước và sự cố",
    funnelEmpty: "Chưa có ai hoàn thành bước nào.",
    users: (n: string) => `${n} người`,
    stepNames: {
      "3D_Setup_Layer1": "Bước 1 · Tầng đáy giả",
      "3D_Setup_Layer2": "Bước 2 · Nạp cơ chất",
      "3D_Setup_Layer3": "Bước 3 · Khóa yếm khí",
      FAQ_1_Smell: "Sự cố 1 · Bốc mùi hôi",
      FAQ_2_Maggots: "Sự cố 2 · Ruồi giấm, giòi",
      FAQ_3_Liquid: "Sự cố 3 · Đọng dịch rỉ",
      FAQ_4_Mold: "Sự cố 4 · Nấm mốc",
      FAQ_5_Disposal: "Sự cố 5 · Xử lý đầu ra",
    } as Record<string, string>,
  },
};
